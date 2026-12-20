package codex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/pelletier/go-toml/v2"

	"zss.local/zai/internal/manager/provider"
)

func (Adapter) DefaultHome() (string, error) {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return filepath.Abs(home)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(home, ".codex"))
}

func (Adapter) CredentialPath(home string) string {
	return filepath.Join(home, "auth.json")
}

// CheckStorage checks the selected home's configuration without invoking Codex
// against live credentials. Codex defaults to file storage when unset.
func (Adapter) CheckStorage(home string) error {
	_, err := fileStorageConfig(home)
	return err
}

func fileStorageConfig(home string) (map[string]any, error) {
	config, err := readStorageConfig(home)
	if err != nil {
		return nil, err
	}
	mode, err := configuredStorage(config)
	if err != nil {
		return nil, err
	}
	if mode != "file" {
		return nil, fmt.Errorf("Codex credential storage %q is unsupported here: use file storage", mode)
	}
	return config, nil
}

func readStorageConfig(home string) (map[string]any, error) {
	path := filepath.Join(home, "config.toml")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	const maxConfigSize = 4 << 20
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxConfigSize {
		return nil, errors.New("cannot verify Codex storage: expected a readable regular config.toml up to 4 MiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot verify Codex storage: could not read config.toml")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxConfigSize+1))
	if err != nil || len(raw) > maxConfigSize {
		return nil, errors.New("cannot verify Codex storage: could not read config.toml")
	}
	// TOML errors can include lines from the user's config, including secrets.
	var config map[string]any
	if err := toml.Unmarshal(raw, &config); err != nil {
		return nil, errors.New("cannot verify Codex storage: invalid config.toml")
	}
	return config, nil
}

func selectedConfig(config map[string]any) (map[string]any, bool) {
	name, _ := config["profile"].(string)
	if name == "" {
		return nil, false
	}
	profiles, _ := config["profiles"].(map[string]any)
	selected, ok := profiles[name].(map[string]any)
	return selected, ok
}

func configuredStorage(config map[string]any) (string, error) {
	mode := "file"
	selected, _ := selectedConfig(config)
	for _, section := range []map[string]any{config, selected} {
		if value, set := section["cli_auth_credentials_store"]; set {
			text, _ := value.(string)
			switch text {
			case "file", "keyring":
				mode = text
			case "auto", "ephemeral":
				return text, fmt.Errorf("Codex credential storage %q is unsupported: choose file or keyring explicitly", text)
			default:
				return "unknown", errors.New("cannot verify Codex storage: invalid cli_auth_credentials_store in config.toml")
			}
		}
	}
	return mode, nil
}

func (Adapter) OpenCredentialStore(home string) (provider.CredentialStore, error) {
	_, store, err := liveStorageConfig(home)
	return store, err
}

func liveStorageConfig(home string) (map[string]any, provider.CredentialStore, error) {
	config, err := readStorageConfig(home)
	if err != nil {
		return nil, nil, err
	}
	mode, err := configuredStorage(config)
	if err != nil {
		return nil, nil, err
	}
	switch mode {
	case "file":
		return config, nil, nil
	case "keyring":
		store, err := openKeyring(home, config)
		return config, store, err
	default:
		return nil, nil, errors.New("unsupported Codex credential storage")
	}
}

func configureFileStorage(home string) error {
	return writePrivate(filepath.Join(home, "config.toml"), []byte("cli_auth_credentials_store = \"file\"\n"))
}

func writePrivate(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

// StageCredentials preserves the complete document, including other sessions.
// Login status checks whether this Codex installation can load it locally.
func (a Adapter) StageCredentials(ctx context.Context, home string, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := configureFileStorage(home); err != nil {
		return err
	}
	if err := writePrivate(a.CredentialPath(home), raw); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd, err := isolatedCommand(ctx, home, "--no-daemon", "login", "status")
	if err != nil {
		return err
	}
	// Leave stdin, stdout and stderr disconnected. Status can reveal key data.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("Codex login status: %w", ctx.Err())
		}
		return fmt.Errorf("Codex could not load the staged auth.json: %w", provider.ErrInvalidCredentials)
	}
	return nil
}

// Keep noninteractive credential commands isolated from ambient authentication,
// project settings and the user's live home.
func isolatedCommand(ctx context.Context, home string, args ...string) (*exec.Cmd, error) {
	cmd, err := command(ctx, args...)
	if err != nil {
		return nil, err
	}
	cmd.Dir = home
	for _, key := range []string{"CODEX_HOME", "HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA"} {
		cmd.Env = append(cmd.Env, key+"="+home)
	}
	for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "PATHEXT", "COMSPEC", "TMP", "TEMP", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	return cmd, nil
}
