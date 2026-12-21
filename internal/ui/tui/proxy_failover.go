package tui

import (
	"context"

	"zss.local/zai/internal/manager"
)

func (d *dashboard) openProxyFailover() {
	v := d.panel.proxies
	if d.policy == nil || d.policy.ProxyFailover == "" {
		v.message = "Policy unavailable. Press R to reload."
		return
	}
	v.resetPage()
	v.failover = d.policy.ProxyFailover
	if v.failover == manager.ProxyFailoverProfile {
		v.button = 1
	}
}

func (d *dashboard) proxyFailoverView(span int) string {
	v := d.panel.proxies
	status := d.paint("Current  "+v.failover, "1")
	if v.message != "" {
		status = d.paint(v.message, "1;33")
	}
	lines := []string{
		status,
		"Strict   Proxied traffic stays on proxies.",
		"Profile  Use the next profile's own route.",
		d.paint("         A direct route bypasses the proxy.", "33"),
	}
	return d.proxyModal("Proxy failover", lines, min(span, 60), []string{"Strict", "Profile", "Cancel"}, v.button,
		"Tab select   Enter apply   Esc cancel")
}

func (d *dashboard) proxyFailoverKey(key byte) operation {
	v := d.panel.proxies
	if key == 27 || key == 'q' || key == 'Q' {
		v.failover = ""
		v.resetPage()
		v.button = len(proxyActions) - 1
		return nil
	}
	if !v.rendered {
		return nil
	}
	switch key {
	case keyRight, '\t':
		v.button = (v.button + 1) % 3
	case keyLeft, keyBackTab:
		v.button = (v.button + 2) % 3
	case '\r', '\n':
		if v.button == 2 {
			return d.proxyFailoverKey(27)
		}
		mode := []string{manager.ProxyFailoverStrict, manager.ProxyFailoverProfile}[v.button]
		if mode == v.failover {
			return d.proxyFailoverKey(27)
		}
		return d.updateProxies(func(ctx context.Context, m *manager.Manager) (string, error) {
			_, err := proxyService(m).UpdatePolicy(ctx, manager.PolicyOptions{ProxyFailover: mode})
			return "Proxy failover set to " + mode + ".", err
		})
	}
	return nil
}
