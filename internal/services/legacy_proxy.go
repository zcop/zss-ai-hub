package services

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
)

// CheckLegacyProxyStart uses the same compatibility, feature and active profile
// checks for a dashboard launch and either form of the CLI start command.
func CheckLegacyProxyStart(ctx context.Context, m *manager.Manager) error {
	if err := (codex.Adapter{}).CheckLegacyProxy(ctx); err != nil {
		return err
	}
	features, err := m.Features(ctx)
	if err != nil {
		return err
	}
	if !features.Proxy {
		return errors.New("enable the proxy with zai enable features proxy")
	}
	profiles, err := m.Accounts()
	if err != nil {
		return err
	}
	for _, p := range profiles {
		if p.Active && p.Enabled && p.Status == "saved" && p.AuthMode == "chatgpt" {
			return nil
		}
	}
	return errors.New("select a saved ChatGPT profile before starting the proxy")
}

func LegacyProxyLinked(home string) (bool, error) {
	return (codex.Adapter{}).LinkedLegacyProxy(home)
}

func legacyProxyEndpoint(root string, enable bool) (string, error) {
	if !enable {
		return "", nil
	}
	state, err := relay.Status(root)
	if err != nil {
		return "", err
	}
	if !state.Proxy || state.Status != "running" {
		return "", errors.New("start the linked HTTP proxy with zai start proxy first")
	}
	return relay.ProxyURL(root)
}

func PreviewLegacyProxyLink(ctx context.Context, root, home string, enable bool) (codex.ProxyLinkResult, error) {
	endpoint, err := legacyProxyEndpoint(root, enable)
	if err != nil {
		return codex.ProxyLinkResult{}, err
	}
	return (codex.Adapter{}).ConfigureLegacyProxy(ctx, home, endpoint, false)
}

// SetLegacyProxyLink holds both service and working-home locks while editing
// config.toml. The private endpoint never reaches the UI.
func SetLegacyProxyLink(ctx context.Context, m *manager.Manager, enable bool) (codex.ProxyLinkResult, error) {
	var result codex.ProxyLinkResult
	err := relay.WithProxyControl(ctx, m.Root(), func() error {
		endpoint, err := legacyProxyEndpoint(m.Root(), enable)
		if err != nil {
			return err
		}
		return m.EditWorkingConfig(ctx, func(home string) error {
			var err error
			result, err = (codex.Adapter{}).ConfigureLegacyProxy(ctx, home, endpoint, true)
			return err
		})
	})
	return result, err
}
