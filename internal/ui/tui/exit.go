package tui

import (
	"context"

	"zss.local/zai/internal/manager"
)

func (d *dashboard) exitView() string {
	minimize := "Minimize keeps running services in place."
	if d.foreground.running() {
		minimize = "Minimize moves monitoring to the background."
	}
	quit := "Quit stops the shared relay and monitor."
	if d.relay.Proxy {
		quit = "Unlink and stop the legacy proxy before choosing Quit."
	}
	lines := []string{minimize, quit}
	if !d.relay.Proxy && (d.relay.Clients > 0 || d.relay.ActiveRequests > 0 || d.relay.Temporary) {
		lines = append(lines, "Close attached clients before choosing Quit.")
	}
	if d.busy {
		lines = append(lines, "Wait for the current action to finish.")
	}
	return d.dialog("Exit dashboard", lines, []string{"Minimize", "Quit"}, d.panel.offset, "Tab select   Enter confirm   Esc cancel")
}

func (d *dashboard) minimize() operation {
	if d.busy {
		return nil
	}
	d.panel = panel{}
	if d.foreground.running() {
		return d.changeService('q', d.autoStart)
	}
	d.busy = true
	d.serviceRequest = &serviceUpdate{close: true}
	return func(context.Context, *manager.Manager) string { return "" }
}

func (d *dashboard) exitKey(key byte) operation {
	if d.scrollDialog(key) {
		return nil
	}
	switch key {
	case 27, 'q', 'Q':
		d.panel = panel{}
	case '\t', keyBackTab, keyLeft, keyRight:
		d.panel.offset = 1 - d.panel.offset
	case '\r', '\n', ' ':
		if d.busy {
			return nil
		}
		if d.panel.offset == 0 {
			return d.minimize()
		}
		d.panel = panel{}
		return d.changeService('Q', d.autoStart)
	}
	return nil
}
