//go:build linux || darwin

package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// The worker keeps monitor.lock open for its lifetime. Short transactions on
// monitor.json serialize startup, stop requests and diagnostic updates. Neither
// a crashed worker's PID nor a stale status file can keep a lease alive.
type record struct {
	Instance   string `json:"instance"`
	PID        int    `json:"pid"`
	Stopping   bool   `json:"stopping,omitempty"`
	Failed     bool   `json:"failed,omitempty"`
	Watch      bool   `json:"watch,omitempty"`
	Foreground bool   `json:"foreground,omitempty"`
}

func (r record) state() State {
	if r.Instance == "" {
		return State{Status: "stopped"}
	}
	state := State{Status: "running", PID: r.PID, Watch: r.Watch, Foreground: r.Foreground}
	if r.Stopping {
		state.Status = "stopping"
	}
	if r.Failed {
		state.LastError = "Scheduled usage check failed. Check profile health."
	}
	return state
}

func openPrivate(root, name string, create bool) (*os.File, error) {
	flags := os.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if create {
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(filepath.Join(root, name), flags, 0o600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || st.Mode&0o077 != 0 {
		f.Close()
		return nil, errors.New("monitor files must be private regular files owned by this user")
	}
	return f, nil
}

func openControl(root string, create bool) (*os.File, error) {
	f, err := openPrivate(root, "monitor.json", create)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(300 * time.Millisecond)
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("could not acquire monitor control lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func readRecord(f *os.File) (record, error) {
	var r record
	raw, err := io.ReadAll(io.LimitReader(f, 1025))
	if err != nil || len(raw) > 1024 || json.Unmarshal(raw, &r) != nil || r.Instance == "" || r.PID <= 0 {
		return record{}, errors.New("invalid monitor control record")
	}
	return r, nil
}

func publish(f *os.File, r record) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := f.WriteAt(raw, 0); err != nil {
		return err
	}
	return f.Truncate(int64(len(raw)))
}

// claim runs with the control lock held. A nil lease means that another
// process owns it. Never unlink the lock file while other CLIs might open it.
func claim(root string, create bool) (*os.File, error) {
	f, err := openPrivate(root, "monitor.lock", create)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func inspect(root string, stop bool, expected *State) (record, error) {
	f, err := openControl(root, false)
	if errors.Is(err, os.ErrNotExist) {
		return record{}, nil
	}
	if err != nil {
		return record{}, err
	}
	defer f.Close()
	lease, err := claim(root, false)
	if errors.Is(err, os.ErrNotExist) {
		return record{}, nil
	}
	if err != nil {
		return record{}, err
	}
	if lease != nil {
		lease.Close()
		return record{}, nil
	}
	r, err := readRecord(f)
	if err == nil && expected != nil {
		if r.Foreground {
			return r, ErrForegroundActive
		}
		if r.PID != expected.PID || r.Watch != expected.Watch || r.Stopping {
			return r, errors.New("background monitor changed, check service status")
		}
	}
	if err == nil && stop && !r.Stopping {
		r.Stopping = true
		err = publish(f, r)
	}
	return r, err
}

func Status(root string) (State, error) {
	r, err := inspect(root, false, nil)
	return r.state(), err
}

// Stop cancels an in-flight check cooperatively. Report "stopping" if it has
// not drained yet. Never direct a stop request at a replacement instance.
func Stop(ctx context.Context, root string) (State, error) {
	return stop(ctx, root, nil)
}

// StopBackground only hands off a background monitor matching the user's
// confirmation. Check the lease under the same lock as the stop request.
func StopBackground(ctx context.Context, root string, expected State) (State, error) {
	return stop(ctx, root, &expected)
}

func stop(ctx context.Context, root string, expected *State) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	target, err := inspect(root, true, expected)
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for err == nil && target.Stopping {
		select {
		case <-ctx.Done():
			return target.state(), ctx.Err()
		case <-deadline.C:
			return target.state(), nil
		case <-poll.C:
			var current record
			current, err = inspect(root, false, nil)
			if current.Instance != target.Instance {
				return current.state(), err
			}
		}
	}
	return target.state(), err
}
