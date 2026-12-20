//go:build linux || darwin

package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	inspect   byte = 'i'
	attach    byte = 'a'
	stop      byte = 's'
	stopProxy byte = 'p'
)

// Keep the private control socket separate from the HTTPS model port.
// The kernel closes a client's attachment when its launcher exits or crashes.
func privateDir(root string, create bool) (string, error) {
	path := filepath.Join(root, "relay")
	if create {
		if err := os.MkdirAll(root, 0700); err != nil {
			return "", errControl
		}
	}
	var st unix.Stat_t
	if err := unix.Stat(root, &st); err != nil {
		return "", err
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return "", errControl
	}
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", errControl
		}
	}
	if err := unix.Lstat(path, &st); err != nil {
		return "", err
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return "", errControl
	}
	return path, nil
}

// An exclusive worker lease survives the launching CLI. Use a shared
// nonblocking probe so concurrent checks cannot mimic a running relay.
func lease(root string, claim bool) (*os.File, error) {
	dir, err := privateDir(root, claim)
	if err != nil {
		return nil, err
	}
	flags, lock := unix.O_RDONLY, unix.LOCK_SH
	if claim {
		flags, lock = unix.O_RDWR|unix.O_CREAT, unix.LOCK_EX
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), flags|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 ||
		st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		f.Close()
		return nil, errControl
	}
	if err := unix.Flock(int(f.Fd()), lock|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, errControl
	}
	return f, nil
}

func Running(root string) (bool, error) {
	f, err := lease(root, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if f == nil {
		return true, nil
	}
	return false, f.Close()
}

func socketPath(root string) string { return filepath.Join(root, "relay", "control.sock") }

func openSocket(root string) (*net.UnixListener, error) {
	path := socketPath(root)
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err == nil {
		if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != uint32(os.Geteuid()) || os.Remove(path) != nil {
			return nil, errControl
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errControl
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, errors.New("cannot open private relay control socket, check permissions and ZAI_HOME path length")
	}
	return listener, nil
}

// Only the owning launcher receives its one-use session material. Public
// status output is encoded solely from State.
type reply struct {
	State   State
	Address string `json:",omitempty"`
	Token   string `json:",omitempty"`
	Busy    bool   `json:",omitempty"`
	Linked  bool   `json:",omitempty"`
}

func (s *worker) serveControl(ctx context.Context, listener *net.UnixListener) error {
	var handlers sync.WaitGroup
	defer handlers.Wait()
	for {
		c, err := listener.AcceptUnix()
		if err != nil {
			return err
		}
		handlers.Go(func() {
			closeOnCancel := context.AfterFunc(ctx, func() { c.Close() })
			defer closeOnCancel()
			s.control(c)
		})
	}
}

func (s *worker) control(c net.Conn) {
	defer c.Close()
	if c.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		return
	}
	var op [1]byte
	if _, err := io.ReadFull(c, op[:]); err != nil {
		return
	}
	var response reply
	switch op[0] {
	case inspect:
	case stop:
		if s.proxy == nil {
			response.Busy = errors.Is(s.stop(), ErrBusy)
		}
	case stopProxy:
		if s.proxy != nil {
			err := s.stop()
			response.Busy, response.Linked = errors.Is(err, ErrBusy), errors.Is(err, ErrProxyLinked)
		}
	case attach:
		if s.temporary || s.proxy != nil {
			break
		}
		token, revoke, err := s.attach()
		if err != nil {
			return
		}
		defer revoke()
		response.Token = token
		response.Address = s.address
	default:
		return
	}
	response.State = s.state()
	if json.NewEncoder(c).Encode(response) != nil || response.Token == "" {
		return
	}
	if c.SetDeadline(time.Time{}) != nil {
		return
	}
	// Only EOF is expected. Any further bytes revoke the session as well.
	_, _ = c.Read(op[:])
}

func request(ctx context.Context, root string, op byte) (reply, net.Conn, error) {
	active, err := Running(root)
	if err != nil {
		return reply{}, nil, err
	}
	if !active {
		return reply{State: State{Status: "stopped"}}, nil, nil
	}
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socketPath(root))
	if err != nil {
		return reply{}, nil, errControl
	}
	var result reply
	if c.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		c.Close()
		return reply{}, nil, errControl
	}
	_, err = c.Write([]byte{op})
	if err != nil || json.NewDecoder(io.LimitReader(c, 4096)).Decode(&result) != nil || (result.State.Status != "running" && result.State.Status != "stopping") {
		c.Close()
		return reply{}, nil, errControl
	}
	if op == attach && c.SetDeadline(time.Time{}) == nil && len(result.Token) >= 32 && result.State.Status == "running" {
		return result, c, nil
	}
	c.Close()
	if op == attach {
		if result.State.Temporary {
			return result, nil, errTemporary
		}
		if result.State.Proxy {
			return result, nil, ErrProxyRunning
		}
		return reply{}, nil, errControl
	}
	return result, nil, nil
}

func Status(root string) (State, error) {
	r, _, err := request(context.Background(), root, inspect)
	return r.State, err
}

func Stop(ctx context.Context, root string) (State, error) {
	return stopWorker(ctx, root, stop)
}

func StopProxy(ctx context.Context, root string) (State, error) {
	starter, err := lockStartup(ctx, root)
	if err != nil {
		return State{}, err
	}
	defer starter.Close()
	return stopWorker(ctx, root, stopProxy)
}

func stopWorker(ctx context.Context, root string, op byte) (State, error) {
	r, _, err := request(ctx, root, op)
	if err != nil {
		return State{}, err
	}
	if r.Busy {
		return r.State, ErrBusy
	}
	if r.Linked {
		return r.State, ErrProxyLinked
	}
	if r.State.Status == "stopped" {
		return r.State, nil
	}
	if r.State.Proxy && op != stopProxy {
		return r.State, ErrProxyRunning
	}
	if !r.State.Proxy && op == stopProxy {
		return r.State, ErrRelayRunning
	}
	// Never send another stop request, even if the service restarts.
	deadline := time.NewTimer(6 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return r.State, ctx.Err()
		case <-deadline.C:
			return r.State, nil
		case <-tick.C:
			if active, err := Running(root); err != nil || !active {
				return State{Status: "stopped"}, err
			}
		}
	}
}
