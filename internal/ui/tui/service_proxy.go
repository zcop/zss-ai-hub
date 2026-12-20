package tui

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/relay"
	"zss.local/zai/internal/services"
)

func legacyProxyLink(home string) string {
	if home == "" {
		return "unknown"
	}
	linked, err := services.LegacyProxyLinked(home)
	if err != nil {
		return "unknown"
	}
	if linked {
		return "linked"
	}
	return "unlinked"
}

func (d *dashboard) legacyProxyStatus() string {
	switch {
	case d.relay.Status == "", d.relay.Status == "unknown":
		return "unknown"
	case d.relay.Proxy:
		return d.relay.Status
	}
	return "stopped"
}

func (d *dashboard) confirmLegacyProxy(key byte) {
	var action byte
	switch {
	case key == '5' && d.proxyLink == "linked":
		action = unlinkLegacy
	case key == '5' && d.proxyLink != "unlinked":
		d.message = "Cannot verify the working config.toml."
	case key == '5' && d.legacyProxyStatus() != "running":
		d.message = "Start the legacy HTTP proxy with 4 before linking."
	case key == '5':
		action = linkLegacy
	case d.relay.Status == "stopped":
		action = startLegacy
	case d.relay.Status != "running":
		d.message = "Cannot change the proxy. Press 2 for status."
	case !d.relay.Proxy:
		d.message = "The HTTPS relay is running. Leave the legacy proxy off."
	case d.proxyLink == "linked":
		d.message = "Unlink config.toml with 5 before stopping the proxy."
	default:
		action = stopLegacy
	}
	if action != 0 {
		d.panel = panel{kind: panelConfirm, action: action}
	}
}

func (u *serviceUpdate) legacyProxyChange(action byte) operation {
	return func(ctx context.Context, m *manager.Manager) string {
		switch action {
		case linkLegacy, unlinkLegacy:
			result, err := services.SetLegacyProxyLink(ctx, m, action == linkLegacy)
			if err != nil && !result.Changed {
				return "Could not update config.toml. Check zai status proxy."
			}
			u.proxyLink = "unlinked"
			if result.Linked {
				u.proxyLink = "linked"
			}
			if result.RestartFailed {
				return "Updated config.toml. Restart the Codex daemon."
			}
			return "Working config.toml " + u.proxyLink + "."
		case startLegacy:
			if err := services.CheckLegacyProxyStart(ctx, m); err != nil {
				return "Cannot start proxy. Check the profile and zai status proxy --check."
			}
			home, err := m.DefaultHome()
			if err != nil {
				return "Cannot locate the working Codex home."
			}
			state, err := relay.StartProxy(ctx, m.Root(), home)
			if err != nil {
				return "Proxy start failed. Check zai status proxy."
			}
			u.state.Relay = state
			return "Legacy HTTP proxy " + state.Status
		case stopLegacy:
			state, err := relay.StopProxy(ctx, m.Root())
			switch {
			case errors.Is(err, relay.ErrBusy):
				return "Wait for active proxy requests to finish."
			case errors.Is(err, relay.ErrProxyLinked):
				return "Unlink config.toml with 5 before stopping the proxy."
			case err != nil:
				return "Proxy stop failed. Check zai status proxy."
			}
			u.state.Relay = state
			return "Legacy HTTP proxy " + state.Status
		}
		return "Unknown proxy action."
	}
}
