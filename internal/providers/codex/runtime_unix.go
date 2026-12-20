//go:build unix

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// DaemonState only inspects an existing listener. Treat an unverified home,
// unresponsive daemon or a replaced socket as unknown, never idle.
func (Adapter) DaemonState(ctx context.Context, home string) string {
	if !validDaemonHome(home) {
		return "unknown"
	}
	running, err := idleDaemon(ctx, home)
	switch {
	case errors.Is(err, errDaemonBusy):
		return "busy"
	case err != nil:
		return "unknown"
	case running:
		return "idle"
	default:
		return "stopped"
	}
}

func validDaemonHome(home string) bool {
	dir, err := os.Lstat(home)
	return err == nil && filepath.IsAbs(home) && dir.IsDir() && ownedByUser(dir)
}
