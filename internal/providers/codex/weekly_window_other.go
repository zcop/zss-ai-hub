//go:build !linux && !darwin

package codex

import (
	"context"
	"errors"
)

func (Adapter) StartWeeklyWindow(context.Context, string, []byte) error {
	return errors.New("starting an idle weekly window is unsupported on this platform")
}
