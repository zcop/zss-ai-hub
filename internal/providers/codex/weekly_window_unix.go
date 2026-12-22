//go:build linux || darwin

package codex

import (
	"context"
	"errors"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

var errWeeklyWindowStart = errors.New("Codex could not start the idle weekly window")

// StartWeeklyWindow sends one isolated prompt that consumes quota. The
// manager authorizes it separately from read-only usage checks.
func (a Adapter) StartWeeklyWindow(ctx context.Context, home string, raw []byte) error {
	login, err := renewalLogin(raw)
	if err != nil || login.user == "" || login.workspace == "" || login.expiry == nil || !login.expiry.After(time.Now()) {
		return errWeeklyWindowStart
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd, err := isolatedCommand(ctx, home, "--no-daemon", "exec", "--ephemeral", "--sandbox", "read-only", "--skip-git-repo-check", "--color", "never", "Reply with exactly PING. Do not use tools.")
	if err != nil {
		return errWeeklyWindowStart
	}
	if err := a.verifyRPCTarget(home, raw, "chatgpt", login.workspace); err != nil {
		return errWeeklyWindowStart
	}
	// A Node wrapper may spawn a native client. Stop the whole group on
	// cancellation before releasing the manager's route and usage lease.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return unix.Kill(-cmd.Process.Pid, unix.SIGKILL) }
	if err := cmd.Run(); err != nil {
		return errWeeklyWindowStart
	}
	return nil
}
