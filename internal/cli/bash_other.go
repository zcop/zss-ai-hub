//go:build !linux && !darwin

package cli

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
)

var errShellUnsupported = errors.New("Codex shell integration requires Linux, WSL or macOS")

func setupShellOnStart(context.Context, *manager.Manager) string {
	return errShellUnsupported.Error()
}

func shellCommand(context.Context, string, []string, manager.Terminal) error {
	return errShellUnsupported
}

func bashLaunch(context.Context, []string, manager.Terminal) error {
	return errShellUnsupported
}
