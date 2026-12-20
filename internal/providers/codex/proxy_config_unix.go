//go:build linux || darwin

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
)

const proxyMarker = "# ZAI linked HTTP proxy\n"
const proxyEnd = "# End ZAI linked HTTP proxy\n"

type ProxyLinkResult struct {
	Linked        bool `json:"linked"`
	WouldChange   bool `json:"would_change"`
	Changed       bool `json:"changed"`
	RestartFailed bool `json:"restart_failed,omitempty"`
}

// CheckLegacyProxy probes a signed-out, isolated client. Any workspace
// routing metadata indicates a new client that requires HTTPS.
func (Adapter) CheckLegacyProxy(ctx context.Context) error {
	home, err := os.MkdirTemp("", "zai-proxy-check-")
	if err != nil {
		return errors.New("cannot create an isolated Codex test home")
	}
	defer os.RemoveAll(home)
	home, err = filepath.EvalSymlinks(home)
	if err != nil || configureFileStorage(home) != nil {
		return errors.New("cannot configure the isolated Codex test home")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd, err := isolatedCommand(ctx, home, "app-server", "--listen", "stdio://")
	if err != nil {
		return err
	}
	const disabledProxy = "http://127.0.0.1:1"
	cmd.Env = append(cmd.Env, "HTTP_PROXY="+disabledProxy, "HTTPS_PROXY="+disabledProxy, "ALL_PROXY="+disabledProxy)
	return withStdioRPCCommand(ctx, cmd, func(rpc *daemonRPC) error {
		var account map[string]json.RawMessage
		if rpc.initialize(home) != nil || rpc.call("account/read", map[string]bool{"refreshToken": false}, &account) != nil || account["account"] == nil {
			return errors.New("cannot verify legacy Codex HTTP proxy compatibility")
		}
		if _, requiresHTTPS := account["workspaceRouting"]; requiresHTTPS {
			return errors.New("this Codex version requires HTTPS for workspace routing, use zai launch codex --relay")
		}
		return nil
	})
}

// LinkedLegacyProxy reports the presence of ZAI's own managed block.
func (Adapter) LinkedLegacyProxy(home string) (bool, error) {
	raw, err := readProxyConfig(home)
	if err != nil {
		return false, err
	}
	_, existing, err := splitProxyConfig(raw)
	return existing != "", err
}

// ConfigureLegacyProxy applies a reversible config change while the daemon
// is paused. An empty endpoint removes only ZAI's own block.
func (a Adapter) ConfigureLegacyProxy(ctx context.Context, home, endpoint string, apply bool) (result ProxyLinkResult, problem error) {
	if activationHome(home) != nil || endpoint != "" && !legacyProxyPattern.MatchString(endpoint) {
		return result, errors.New("cannot verify the working home or linked proxy endpoint")
	}
	original, err := readProxyConfig(home)
	if err != nil {
		return result, err
	}
	cleaned, existing, err := splitProxyConfig(original)
	if err != nil {
		return result, err
	}
	result.Linked = existing != ""
	next := cleaned
	if endpoint != "" {
		if err := checkProxyConfig(cleaned); err != nil {
			return result, err
		}
		if err := a.CheckLegacyProxy(ctx); err != nil {
			return result, err
		}
		next = append([]byte(proxyMarker+`chatgpt_base_url = "`+endpoint+"\"\n"+proxyEnd), cleaned...)
	}
	result.WouldChange = !bytes.Equal(original, next)
	if !apply || !result.WouldChange {
		return result, nil
	}
	resume, err := a.PauseForRenewal(ctx, home)
	if err != nil {
		return result, err
	}
	defer func() {
		if err := resume(); err != nil {
			result.RestartFailed = true
			problem = errors.Join(problem, err)
		}
	}()
	if err := writeProxyConfig(home, next, func() error {
		if latest, err := readProxyConfig(home); err != nil || !bytes.Equal(latest, original) {
			return errors.New("Codex configuration changed during the proxy update")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return a.CheckPaused(home)
	}); err != nil {
		return result, err
	}
	result.Changed, result.Linked = true, endpoint != ""
	return result, nil
}

func readProxyConfig(home string) ([]byte, error) {
	const maxConfig = 4 << 20
	path := filepath.Join(home, "config.toml")
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	failure := errors.New("cannot read a safe working Codex config.toml")
	if err != nil {
		return nil, failure
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !ownedByUser(info) || !info.Mode().IsRegular() || info.Size() > maxConfig {
		return nil, failure
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxConfig+1))
	if err != nil || len(raw) > maxConfig {
		return nil, failure
	}
	return raw, nil
}

func splitProxyConfig(raw []byte) ([]byte, string, error) {
	text := string(raw)
	if !strings.Contains(text, proxyMarker) && !strings.Contains(text, proxyEnd) {
		return raw, "", nil
	}
	block, remainder, ok := strings.Cut(text, proxyEnd)
	setting, wasPrefixed := strings.CutPrefix(block, proxyMarker+`chatgpt_base_url = "`)
	endpoint, wasClosed := strings.CutSuffix(setting, "\"\n")
	if !ok || !wasPrefixed || !wasClosed || !legacyProxyPattern.MatchString(endpoint) ||
		strings.Contains(remainder, proxyMarker) || strings.Contains(remainder, proxyEnd) {
		return nil, "", errors.New("cannot verify the managed ZAI proxy block")
	}
	return []byte(remainder), endpoint, nil
}

func checkProxyConfig(raw []byte) error {
	var config map[string]any
	if toml.Unmarshal(raw, &config) != nil {
		return errors.New("cannot enable the proxy with invalid Codex configuration")
	}
	name, _ := config["profile"].(string)
	profiles, _ := config["profiles"].(map[string]any)
	active, _ := profiles[name].(map[string]any)
	for _, section := range []map[string]any{config, active} {
		if _, exists := section["chatgpt_base_url"]; exists {
			return errors.New("Codex already has a chatgpt_base_url setting")
		}
		if model, exists := section["model_provider"]; exists && model != "openai" {
			return errors.New("the legacy proxy requires Codex's default OpenAI provider")
		}
		overrides, _ := section["model_providers"].(map[string]any)
		if _, exists := overrides["openai"]; exists {
			return errors.New("the legacy proxy requires Codex's default OpenAI provider")
		}
	}
	return nil
}

func writeProxyConfig(home string, raw []byte, guard func() error) error {
	file, err := os.CreateTemp(home, ".zai-config-")
	if err != nil {
		return errors.New("cannot stage a private Codex configuration")
	}
	defer os.Remove(file.Name())
	_, err = file.Write(raw)
	if errors.Join(err, file.Sync(), file.Close()) != nil {
		return errors.New("cannot write the staged Codex configuration")
	}
	if err := guard(); err != nil {
		return err
	}
	if os.Rename(file.Name(), filepath.Join(home, "config.toml")) != nil {
		return errors.New("cannot replace config.toml")
	}
	return nil
}
