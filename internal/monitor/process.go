//go:build linux || darwin

package monitor

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const parentMarker = "ZAI_MONITOR_PARENT"

// Start launches the same executable in a detached session. A child may only
// start checking after taking the lease and notifying its waiting parent.
// Callers can override environment entries that depend on their working directory.
func Start(ctx context.Context, root string, overrides ...string) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return State{}, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return State{}, err
	}
	current, err := Status(root)
	if err == nil && current.Foreground {
		return current, ErrForegroundActive
	}
	if err != nil || current.Status != "stopped" {
		return current, err
	}
	binary, err := os.Executable()
	if err != nil {
		return State{}, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return State{}, err
	}
	defer reader.Close()
	cmd := exec.Command(binary, ChildCommand)
	cmd.Dir = root
	// Watch requires explicit opt-in on every start, including after the
	// parent inherited an unrelated monitor's environment.
	cmd.Env = append(os.Environ(), watchMarker+"=0")
	cmd.Env = append(cmd.Env, overrides...)
	cmd.Env = append(cmd.Env, "ZAI_HOME="+root, parentMarker+"="+strconv.Itoa(os.Getpid()))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{writer}
	err = cmd.Start()
	writer.Close()
	if err != nil {
		return State{}, errors.New("cannot start the usage monitor")
	}
	go cmd.Wait()
	// Closing the pipe on timeout or cancellation prevents a late worker
	// from silently starting after the parent has reported a failure.
	if err := reader.SetReadDeadline(time.Now().Add(6 * time.Second)); err != nil {
		return State{}, err
	}
	stop := context.AfterFunc(ctx, func() { reader.Close() })
	defer stop()
	var ready [1]byte
	if _, err := io.ReadFull(reader, ready[:]); err != nil || ready[0] != 1 {
		if err := ctx.Err(); err != nil {
			return State{}, err
		}
		return State{}, errors.New("usage monitor did not start, check the catalog and monitor file permissions")
	}
	state, err := Status(root)
	if err == nil && state.Foreground {
		err = ErrForegroundActive
	}
	return state, err
}

func readyPipe() (*os.File, error) {
	err := errors.New("use zai start monitor to launch the usage monitor")
	if os.Getenv(parentMarker) != strconv.Itoa(os.Getppid()) {
		return nil, err
	}
	const fd = 3 // first and only descriptor in cmd.ExtraFiles
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, err
	}
	flags, e := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if e != nil || flags&unix.O_ACCMODE != unix.O_WRONLY {
		return nil, err
	}
	unix.CloseOnExec(fd)
	os.Unsetenv(parentMarker)
	return os.NewFile(fd, "monitor-ready"), nil
}

// register resolves simultaneous starts under the same control lock. Only
// the worker holding the lease may publish a new instance identifier.
func register(root string, foreground, watch bool) (*os.File, record, error) {
	control, err := openControl(root, true)
	if err != nil {
		return nil, record{}, err
	}
	defer control.Close()
	lease, err := claim(root, true)
	if err != nil || lease == nil {
		return nil, record{}, err
	}
	r := record{Instance: rand.Text(), PID: os.Getpid(), Watch: watch, Foreground: foreground}
	if err := publish(control, r); err != nil {
		lease.Close()
		return nil, record{}, err
	}
	return lease, r, nil
}

// Run is only for the detached child. No standard streams or terminal
// descriptors are inherited by this process.
func Run(ctx context.Context, root string, refresh Refresh, extra ...Refresh) error {
	ready, err := readyPipe()
	if err != nil {
		return err
	}
	defer ready.Close()
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	lease, r, err := register(root, false, WatchRequested())
	if err != nil {
		return err
	}
	if lease != nil {
		defer lease.Close()
	}
	_, err = ready.Write([]byte{1})
	ready.Close()
	if err != nil || lease == nil {
		return err
	}
	return runChecks(ctx, root, r.Instance, refresh, extra...)
}
