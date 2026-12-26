package worker

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func prepare(cmd *exec.Cmd, home, temp string) {
	unixEnvironment(cmd, home, temp)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// Keep the leader's PID reserved until its descendants have been stopped.
func (p *nativeProcess) reap(cmd *exec.Cmd) {
	fd, err := unix.Kqueue()
	if err == nil {
		defer unix.Close(fd)
		unix.CloseOnExec(fd)
		change := unix.Kevent_t{Ident: uint64(p.pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
		var events [1]unix.Kevent_t
		for {
			_, err = unix.Kevent(fd, []unix.Kevent_t{change}, events[:], nil)
			if err != unix.EINTR {
				break
			}
		}
	}
	p.killGroup()
	_ = cmd.Wait()
	close(p.done)
}
