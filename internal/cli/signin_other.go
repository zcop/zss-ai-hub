//go:build !windows

package cli

import (
	"context"

	"zss.local/zai/internal/manager"
)

func signInCommand(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	return providerCommand(ctx, command, args, terminal)
}
