package antigravity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/providers/antigravity/worker"
)

var errDiscovery = errors.New("Antigravity discovery failed, check the native CLI and profile")

type boundedOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 1<<20 {
		b.overflow = true
		return 0, errDiscovery
	}
	return b.buf.Write(p)
}

// Do not inherit the working directory, gateway, API keys, keyring or
// proxy settings. The CLI owns renewal within this profile's private home.
func probeCommand(ctx context.Context, home string, expected []byte, args ...string) (*exec.Cmd, error) {
	binary, err := worker.NativeExecutable()
	if err != nil {
		return nil, ErrMissingCLI
	}
	if !safeDirectory(home, true) {
		return nil, errDirectory
	}
	login, err := loadLogin(filepath.Join(home, ".gemini"), true)
	if err != nil || !bytes.Equal(login.raw, expected) {
		return nil, provider.ErrInvalidCredentials
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = home
	cmd.Env = privateEnvironment(home)
	cmd.WaitDelay = time.Second
	return cmd, nil
}

func (a Adapter) probe(ctx context.Context, home string, expected []byte, args ...string) ([]byte, error) {
	cmd, err := probeCommand(ctx, home, expected, args...)
	if err != nil {
		return nil, err
	}
	var out boundedOutput
	cmd.Stdout = &out
	if err = cmd.Run(); err != nil {
		return nil, errDiscovery
	}
	return out.buf.Bytes(), nil
}

func privateEnvironment(home string) []string {
	env := []string{"HOME=" + home, "LANG=C.UTF-8", "DBUS_SESSION_BUS_ADDRESS=disabled:",
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"), "XDG_CACHE_HOME=" + filepath.Join(home, ".cache")}
	if runtime.GOOS == "windows" {
		env = append(env, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1")
		env = append(env, "USERPROFILE="+home, "APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"))
	}
	for _, key := range []string{"PATH", "SystemRoot", "TEMP", "TMP"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func (Adapter) ParseIdentity(raw []byte, mode string) (provider.AccountIdentity, error) {
	doc, err := parseLogin(raw)
	if err != nil || mode != "google_oauth" {
		return provider.AccountIdentity{}, provider.ErrInvalidCredentials
	}
	if _, err = doc.info(); err != nil {
		return provider.AccountIdentity{}, err
	}
	for _, candidate := range []string{doc.IDEmail, doc.Email, doc.Token.Email} {
		if email := strings.TrimSpace(candidate); email != "" {
			return provider.AccountIdentity{Email: email}, nil
		}
	}
	return provider.AccountIdentity{}, nil
}

var modelRow = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,127})\t([A-Za-z0-9][A-Za-z0-9 ._()+-]{0,127})$`)

func (a Adapter) ListModels(ctx context.Context, home string, expected []byte) ([]provider.Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := a.probe(ctx, home, expected, "models")
	if err != nil {
		return nil, err
	}
	var models []provider.Model
	seen := map[string]bool{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		row := modelRow.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if row == nil || !strings.Contains(row[1], "-") || seen[row[1]] {
			continue
		}
		seen[row[1]] = true
		models = append(models, provider.Model{ID: row[1], Name: strings.TrimSpace(row[2])})
		if len(models) == 128 {
			break
		}
	}
	if len(models) == 0 {
		return nil, errDiscovery
	}
	return models, nil
}
func (Adapter) ModelCacheKey(string) string {
	path, err := worker.NativeExecutable()
	if err != nil {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s:%d:%d", path, st.Size(), st.ModTime().UnixNano())
}
