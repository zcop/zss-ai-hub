//go:build !linux && !darwin

package codex

import (
	"context"
	"errors"
)

func (Adapter) ConfigureCredentialStorage(context.Context, string, string) error {
	return errors.New("working credential storage configuration requires Linux or macOS")
}
