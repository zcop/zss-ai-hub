//go:build linux || darwin

package codex

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const storageMarker = "# ZAI credential storage\n"

// ConfigureCredentialStorage selects a native store in an empty working
// home. Saved profiles continue to use private files.
func (a Adapter) ConfigureCredentialStorage(ctx context.Context, home, mode string) error {
	if mode != "file" && mode != "keyring" {
		return errors.New("choose file or keyring credential storage")
	}
	if err := activationHome(home); err != nil {
		return err
	}
	original, err := readProxyConfig(home)
	if err != nil {
		return err
	}
	if _, endpoint, err := splitProxyConfig(original); err != nil || endpoint != "" {
		return errors.New("unlink the proxy before changing Codex storage")
	}
	var config map[string]any
	if err := toml.Unmarshal(original, &config); err != nil {
		return errors.New("cannot verify Codex storage configuration")
	}
	current, err := configuredStorage(config)
	if err == nil && current == mode {
		return nil
	}
	if err != nil {
		return err
	}
	var rest []byte
	if after, ok := strings.CutPrefix(string(original), storageMarker); ok {
		line, suffix, newline := strings.Cut(after, "\n")
		if !newline || line != `cli_auth_credentials_store = "`+current+`"` {
			return errors.New("cannot verify the managed credential storage setting")
		}
		config = nil
		if toml.Unmarshal([]byte(suffix), &config) != nil {
			return errors.New("cannot verify remaining Codex configuration")
		}
		rest = []byte(suffix)
	} else {
		rest = original
	}
	profile, _ := selectedConfig(config)
	for _, section := range []map[string]any{config, profile} {
		if _, exists := section["cli_auth_credentials_store"]; exists {
			return errors.New("update the existing cli_auth_credentials_store in Codex config.toml")
		}
	}
	if mode == "keyring" {
		if _, err := openKeyring(home, config); err != nil {
			return err
		}
	}
	lock, err := a.LockCredentials(home)
	if err != nil {
		return err
	}
	defer lock.Close()
	next := append([]byte(storageMarker+`cli_auth_credentials_store = "`+mode+"\"\n"), rest...)
	return writeProxyConfig(home, next, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := a.CheckPaused(home); err != nil {
			return err
		}
		if latest, err := readProxyConfig(home); err != nil || !bytes.Equal(latest, original) {
			return errors.New("Codex configuration changed, retry the storage selection")
		}
		if _, err := os.Lstat(filepath.Join(home, "auth.json")); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("sign out of the working profile before changing its credential store")
		}
		if current == "keyring" {
			store, err := a.OpenCredentialStore(home)
			if err != nil {
				return err
			}
			if store == nil {
				return errors.New("Codex storage changed, retry the storage selection")
			}
			if _, err := store.Read(); !errors.Is(err, fs.ErrNotExist) {
				return errors.New("sign out of the keyring login before changing its credential store")
			}
		}
		return nil
	})
}
