//go:build linux || darwin

package codex

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
)

func activationHome(home string) error {
	dir, err := os.Lstat(home)
	if err != nil || !filepath.IsAbs(home) || !dir.IsDir() || !ownedByUser(dir) {
		return errors.New("expected an existing Codex home owned by this user")
	}
	return nil
}

// CheckActivation is a local preflight suitable for repeating just before
// a swap. Do not launch Codex or write the document while checking it. The
// caller transfers the exact bytes, including inactive sessions and metadata.
func (Adapter) CheckActivation(home string, raw []byte) error {
	return checkTransfer(home, raw, true)
}

// CheckCapture allows an outgoing login to be saved even when its grant
// needs repair. The same target storage and identity restrictions apply.
func (Adapter) CheckCapture(home string, raw []byte) error {
	return checkTransfer(home, raw, false)
}

func checkTransfer(home string, raw []byte, activate bool) error {
	if err := activationHome(home); err != nil {
		return err
	}
	var config map[string]any
	var err error
	if activate {
		config, _, err = liveStorageConfig(home)
	} else {
		config, err = fileStorageConfig(home)
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 || len(raw) > 1<<20 {
		return provider.ErrInvalidCredentials
	}
	login, err := readCredentialDocument(raw)
	if err != nil {
		return provider.ErrInvalidCredentials
	}
	mode := "chatgpt"
	if login.APIKey != "" {
		mode = "apikey"
		if login.Mode != "" && login.Mode != "apikey" || !validAPIKey([]byte(login.APIKey)) ||
			login.Tokens.Access != "" || login.Tokens.Refresh != "" || login.Tokens.ID != "" || login.Tokens.AccountID != "" {
			return provider.ErrInvalidCredentials
		}
	} else {
		access := strings.TrimSpace(login.Tokens.Access) != ""
		refresh := strings.TrimSpace(login.Tokens.Refresh) != ""
		if login.readChatGPT() != nil || !access && (activate || !refresh) {
			return provider.ErrInvalidCredentials
		}
		// An explicit switch can let Codex renew an expired grant itself.
		if activate && !refresh && login.expiry != nil && !login.expiry.After(time.Now()) {
			return errors.New("Codex login expired without a refresh token, sign in again")
		}
	}
	if !safeProfileConfig(config, mode, login.workspace) {
		return errors.New("the target Codex provider, login method or workspace is incompatible with this profile")
	}
	return nil
}

// PrepareProfileHome configures an empty manager-created directory. Credentials
// are placed separately by the manager's shared-home transaction.
func (Adapter) PrepareProfileHome(home string) error {
	if err := activationHome(home); err != nil {
		return err
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		return errors.New("expected an empty Codex profile directory")
	}
	return configureFileStorage(home)
}
