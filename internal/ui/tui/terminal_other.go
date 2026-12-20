//go:build !darwin && !linux

package tui

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
)

var ErrTTY = errors.New("the terminal dashboard currently supports Linux and macOS")

func Interactive(manager.Terminal) bool { return false }

func RunWithNotice(context.Context, *manager.Manager, manager.Terminal, string) error {
	return ErrTTY
}
