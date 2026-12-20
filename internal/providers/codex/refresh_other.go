//go:build !linux && !darwin

package codex

import (
	"context"
	"errors"
)

func (Adapter) RefreshSession(context.Context, string, []byte) error {
	return errors.New("Codex session refresh currently requires Linux or macOS")
}
