package codex

import (
	"errors"
	"io/fs"
	"path/filepath"
)

type CredentialStorageStatus struct {
	Mode      string `json:"mode"`
	Supported bool   `json:"supported"`
	Error     string `json:"error,omitempty"`
}

// CredentialStatusForHome checks configuration and prerequisites without reading
// either account documents or keyring contents.
func (Adapter) CredentialStatusForHome(home string) (CredentialStorageStatus, error) {
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	} else if !errors.Is(err, fs.ErrNotExist) {
		return CredentialStorageStatus{}, errors.New("cannot verify the Codex home")
	}
	config, err := readStorageConfig(home)
	if err != nil {
		return CredentialStorageStatus{Mode: "unknown", Error: err.Error()}, nil
	}
	mode, err := configuredStorage(config)
	if err != nil {
		return CredentialStorageStatus{Mode: mode, Error: err.Error()}, nil
	}
	if mode == "keyring" {
		if _, err := openKeyring(home, config); err != nil {
			return CredentialStorageStatus{Mode: mode, Error: err.Error()}, nil
		}
	}
	return CredentialStorageStatus{Mode: mode, Supported: true}, nil
}

// ConfiguredCredentialMode reads the configured backend for display without
// opening the keyring or accessing any credential.
func (Adapter) ConfiguredCredentialMode(home string) (string, error) {
	config, err := readStorageConfig(home)
	if err != nil {
		return "", err
	}
	return configuredStorage(config)
}
