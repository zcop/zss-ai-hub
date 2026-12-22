//go:build !linux && !darwin

package codex

import (
	"context"

	"zss.local/zai/internal/manager/provider"
)

// Leave sign-in to the native CLI where private callback input is unavailable.
func browserLogin(context.Context, string, provider.Terminal, string) (bool, error) {
	return false, nil
}
