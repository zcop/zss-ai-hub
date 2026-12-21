package tui

import (
	"context"
	"fmt"
	"time"

	"zss.local/zai/internal/manager"
	proxymanager "zss.local/zai/internal/proxy/manager"
)

type proxyTab byte

const (
	proxyTabOverview proxyTab = iota
	proxyTabRoutes
	proxyTabHealth
	proxyTabPolicy
)

func proxyService(m *manager.Manager) proxymanager.Service { return proxymanager.New(m) }

func proxyTabName(tab proxyTab) string {
	switch tab {
	case proxyTabRoutes:
		return "Routes"
	case proxyTabHealth:
		return "Health"
	case proxyTabPolicy:
		return "Policy"
	default:
		return "Overview"
	}
}

func proxyTabKey(key byte) (proxyTab, bool) {
	switch key {
	case '1':
		return proxyTabOverview, true
	case '2':
		return proxyTabRoutes, true
	case '3':
		return proxyTabHealth, true
	case '4':
		return proxyTabPolicy, true
	default:
		return proxyTabOverview, false
	}
}

func (d *dashboard) proxyTabs(tab proxyTab, width int) string {
	labels := []string{"1 Overview", "2 Routes", "3 Health", "4 Policy"}
	line := ""
	for i, label := range labels {
		if i > 0 {
			line += "   "
		}
		if proxyTab(i) == tab {
			line += d.paint("["+label+"]", "1;7")
		} else {
			line += d.paint(label, "36")
		}
	}
	if len(sgrStyle.ReplaceAllString(line, "")) > width {
		return clipped(line, width)
	}
	return line
}

func (d *dashboard) proxyHealthView(span int) string {
	v := d.panel.proxies
	width := span - 4
	lines := []string{d.proxyTabs(proxyTabHealth, width)}
	if v.message != "" {
		lines = append(lines, d.paint(clipped(v.message, width), "1;33"))
	}
	if len(v.endpoints) == 0 {
		lines = append(lines, "No outbound proxies configured.", "Add a proxy from Overview first.")
	} else {
		lines = append(lines, d.paint("  NAME              STATUS       RETRY", "1;36"))
		room := min(len(v.endpoints), max(1, d.height-len(lines)-6))
		first := d.proxyPage(len(v.endpoints), room, v.index, len(lines))
		for i := first; i < first+room; i++ {
			e := v.endpoints[i]
			state := e.Status
			if state == "" {
				state = "unknown"
			}
			retry := "-"
			if e.RetryAt != nil && e.RetryAt.After(time.Now()) {
				retry = interval(e.RetryAt.Sub(time.Now()))
			}
			row := fmt.Sprintf("  %-16s  %-10s  %s", middle(e.Name, 16), state, retry)
			lines = append(lines, d.proxyRow(width, row, i == v.index))
		}
	}
	lines = append(lines,
		d.paint("TCP first-hop check only. It does not send an OpenAI request.", "2"),
		d.paint("A check failure places that endpoint in a short cooldown.", "2"))
	return d.proxyModal("Proxy manager / Health", lines, span,
		[]string{"C Check", "A Check all", "R Reload", "Back"}, v.button,
		"Up/Down select   C check   A check all   R reload   1-4 tabs   Esc close")
}

func (d *dashboard) proxyPolicyView(span int) string {
	v := d.panel.proxies
	width := span - 4
	lines := []string{d.proxyTabs(proxyTabPolicy, width)}
	if d.policy == nil {
		lines = append(lines, "Policy is not loaded. Press R to reload.")
	} else {
		fallback := d.policy.ProxyFallback
		if fallback == "" {
			fallback = manager.ProxyFallbackKill
		}
		lines = append(lines,
			"Proxy failover   "+d.policy.ProxyFailover,
			"Proxy fallback   "+fallback,
			"",
			"Kill-switch blocks requests when the assigned proxy is unavailable.",
			"Direct fallback permits later requests to use local networking.",
			d.paint("Direct fallback is opt-in and may reduce network isolation.", "33"))
	}
	return d.proxyModal("Proxy manager / Policy", lines, min(span, 90),
		[]string{"K Fallback", "F Failover", "R Reload", "Back"}, v.button,
		"K toggle fallback   F failover   R reload   1-4 tabs   Esc close")
}

func (d *dashboard) checkAllProxies() operation {
	return d.updateProxies(func(ctx context.Context, m *manager.Manager) (string, error) {
		checked, err := proxymanager.New(m).CheckAll(ctx)
		if err != nil {
			return "", err
		}
		failed := 0
		for _, endpoint := range checked {
			if endpoint.Status == "cooldown" {
				failed++
			}
		}
		if failed == 0 {
			return fmt.Sprintf("Checked %d proxies. All first hops are reachable.", len(checked)), nil
		}
		return fmt.Sprintf("Checked %d proxies. %d unavailable.", len(checked), failed), nil
	})
}

func (d *dashboard) proxyHealthKey(key byte) operation {
	v := d.panel.proxies
	switch key {
	case 27, 'q', 'Q':
		d.panel = panel{}
		return nil
	case 'c', 'C':
		return d.checkProxy()
	case 'a', 'A':
		return d.checkAllProxies()
	case 'r', 'R':
		return d.loadProxies(nil)
	case keyRight, '\t':
		v.button = (v.button + 1) % 4
	case keyLeft, keyBackTab:
		v.button = (v.button + 3) % 4
	case '\r', '\n':
		switch v.button {
		case 0:
			return d.checkProxy()
		case 1:
			return d.checkAllProxies()
		case 2:
			return d.loadProxies(nil)
		default:
			return d.proxyKey(27)
		}
	default:
		if d.moveProxyCursor(key, &v.index, len(v.endpoints)) {
			v.button, v.message = 0, ""
		}
	}
	return nil
}

func (d *dashboard) proxyPolicyKey(key byte) operation {
	v := d.panel.proxies
	if key == 27 || key == 'q' || key == 'Q' {
		d.panel = panel{}
		return nil
	}
	if d.policy == nil {
		if key == 'r' || key == 'R' {
			return d.loadProxies(nil)
		}
		return nil
	}
	switch key {
	case 'k', 'K':
		fallback := manager.ProxyFallbackKill
		if d.policy.ProxyFallback != manager.ProxyFallbackDirect {
			fallback = manager.ProxyFallbackDirect
		}
		return d.updateProxies(func(ctx context.Context, m *manager.Manager) (string, error) {
			_, err := proxymanager.New(m).UpdatePolicy(ctx, manager.PolicyOptions{ProxyFallback: fallback})
			return "Proxy fallback set to " + fallback + ".", err
		})
	case 'f', 'F':
		d.openProxyFailover()
	case 'r', 'R':
		return d.loadProxies(nil)
	case keyRight, '\t':
		v.button = (v.button + 1) % 4
	case keyLeft, keyBackTab:
		v.button = (v.button + 3) % 4
	case '\r', '\n':
		switch v.button {
		case 0:
			return d.proxyPolicyKey('k')
		case 1:
			return d.proxyPolicyKey('f')
		case 2:
			return d.loadProxies(nil)
		default:
			return d.proxyKey(27)
		}
	}
	return nil
}
