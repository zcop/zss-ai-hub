//go:build linux || darwin

package codex

import (
	"context"
	"errors"
	"io"
	"time"
)

var errWeeklyWindowStart = errors.New("Codex could not start the idle weekly window")

// StartWeeklyWindow sends one isolated, read-only prompt. It is intentionally
// opt-in because the request consumes a small amount of the account allowance.
// Ephemeral mode avoids creating a conversation or changing profile history.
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
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return errWeeklyWindowStart
	}
	return nil
}
