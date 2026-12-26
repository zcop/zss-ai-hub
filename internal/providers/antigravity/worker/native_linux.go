package worker

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func prepare(cmd *exec.Cmd, home, temp string) {
	unixEnvironment(cmd, home, temp)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// A tool can inherit stdout, preventing EOF even if the agent has crashed.
// Observe exit without reaping the leader until its process group is cleaned
// up. This keeps the PID reserved until the final signal has been sent.
func (p *nativeProcess) reap(cmd *exec.Cmd) {
	var info unix.Siginfo
	for unix.Waitid(unix.P_PID, p.pid, &info, unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
	}
	p.killGroup()
	_ = cmd.Wait()
	close(p.done)
}
