//go:build !linux

package codex

import (
	"errors"

	"zss.local/zai/internal/manager/provider"
)

func openKeyring(string, map[string]any) (provider.CredentialStore, error) {
	return nil, errors.New("Codex keyring storage is supported on Linux")
}
