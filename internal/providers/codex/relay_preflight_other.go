//go:build !linux && !darwin

package codex

import (
	"context"
	"errors"
)

func (Adapter) CheckRelayProvider(context.Context, string) error {
	return errors.New("the relay provider check requires Linux or macOS")
}
