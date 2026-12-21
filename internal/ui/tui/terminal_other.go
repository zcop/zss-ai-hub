//go:build !windows && !darwin && !linux

package tui

import (
	"context"
	"errors"
	"os"
	"time"

	"zss.local/zai/internal/manager"
)

var ErrTTY = errors.New("the terminal dashboard currently supports Linux and macOS")

func Interactive(manager.Terminal) bool { return false }

// These stubs keep the shared dashboard loop buildable on unsupported
// platforms. RunWithNotice returns ErrTTY before the loop can be entered.
func terminalSize(*os.File) (int, int, error) { return 0, 0, ErrTTY }

func terminalWait(*os.File, time.Duration) (bool, error) { return false, ErrTTY }

func RunWithNotice(context.Context, *manager.Manager, manager.Terminal, string) error {
	return ErrTTY
}
