//go:build linux || darwin

package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// CheckRelayProvider verifies CLI-scoped provider settings in a disposable
// Codex home. It opens no thread and supplies no real login or relay token.
func (Adapter) CheckRelayProvider(ctx context.Context, address string) error {
	home, err := os.MkdirTemp("", "zai-relay-check-")
	if err != nil {
		return errors.New("cannot create an isolated Codex test home")
	}
	defer os.RemoveAll(home)
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return errors.New("cannot resolve the isolated Codex test home")
	}
	if err := configureFileStorage(home); err != nil {
		return errors.New("cannot configure the isolated Codex test home")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	args := append([]string{"app-server", "--listen", "stdio://", "--strict-config"}, relayProviderArgs(address)...)
	cmd, err := isolatedCommand(ctx, home, args...)
	if err != nil {
		return err
	}
	// Keep any unsolicited app-server requests away from remote services.
	const disabledProxy = "http://127.0.0.1:1"
	cmd.Env = append(cmd.Env, "ZAI_RELAY_TOKEN=zai-local-provider-check-only",
		"HTTP_PROXY="+disabledProxy, "HTTPS_PROXY="+disabledProxy, "ALL_PROXY="+disabledProxy, "NO_PROXY=127.0.0.1")
	errProvider := errors.New("Codex did not load the local Responses relay provider")
	err = withStdioRPCCommand(ctx, cmd, func(rpc *daemonRPC) error {
		if err := rpc.initializeWithCapabilities(home, true); err != nil {
			return errProvider
		}
		var configured struct {
			Config struct {
				ModelProvider  string `json:"model_provider"`
				ModelProviders map[string]struct {
					BaseURL            string `json:"base_url"`
					EnvKey             string `json:"env_key"`
					WireAPI            string `json:"wire_api"`
					SupportsWebsockets *bool  `json:"supports_websockets"`
				} `json:"model_providers"`
			}
		}
		if err := rpc.call("config/read", struct{}{}, &configured); err != nil {
			return errProvider
		}
		p := configured.Config.ModelProviders["zai"]
		if configured.Config.ModelProvider != "zai" || p.BaseURL != "https://"+address+"/v1" ||
			p.EnvKey != "ZAI_RELAY_TOKEN" || p.WireAPI != "responses" ||
			p.SupportsWebsockets == nil || *p.SupportsWebsockets {
			return errProvider
		}
		var account struct {
			RequiresOpenAIAuth *bool
			WorkspaceRouting   *struct{}
		}
		if err := rpc.call("account/read", map[string]bool{"refreshToken": false}, &account); err != nil ||
			account.RequiresOpenAIAuth == nil || *account.RequiresOpenAIAuth || account.WorkspaceRouting != nil {
			return errProvider
		}
		return nil
	})
	if ctx.Err() != nil {
		return fmt.Errorf("Codex relay provider check: %w", ctx.Err())
	}
	return err
}
