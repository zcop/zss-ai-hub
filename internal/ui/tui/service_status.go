package tui

import (
	"context"
	"fmt"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
)

type serviceInfo struct {
	monitorPID     int
	monitorHandoff monitor.State
	daemon         manager.DaemonStatus
	proxyLink      string
}

func (d *dashboard) applyServiceUpdate(update *serviceUpdate) {
	if update.daemon != nil {
		d.daemon = *update.daemon
	}
	if update.proxyLink != "" {
		d.proxyLink = update.proxyLink
	}
}

// Request thread counts only when the status dialog is opened. Keep the
// dialog usable while the local daemon probe runs.
func (d *dashboard) showServiceStatus() operation {
	d.panel = panel{kind: panelServices}
	if d.busy {
		return nil
	}
	update := &serviceUpdate{}
	d.serviceRequest, d.busy = update, true
	d.message = "Checking standalone Codex daemon"
	d.daemon = manager.DaemonStatus{Status: "checking"}
	return func(ctx context.Context, m *manager.Manager) string {
		daemon, err := m.WorkingDaemonDetails(ctx)
		if err != nil || daemon.Status == "" {
			daemon = manager.DaemonStatus{Status: "unknown"}
		}
		update.daemon = &daemon
		return ""
	}
}

func servicePID(label string, pid int) string {
	if pid > 0 {
		return fmt.Sprintf("%s   PID %d", label, pid)
	}
	return label
}

func (d *dashboard) serviceLines() []string {
	monitor := d.monitor
	if d.monitorForeground && monitor == "running" {
		monitor = "dashboard"
	}
	monitor = servicePID(monitor, d.monitorPID)
	relay, legacy := d.relay.Status, d.legacyProxyStatus()
	if d.relay.Proxy {
		relay = "stopped"
		legacy = servicePID(legacy, d.relay.PID)
	} else {
		relay = servicePID(relay, d.relay.PID)
	}
	daemon := d.daemon.Status
	if daemon == "" {
		daemon = "not checked"
	}
	link := d.proxyLink
	if link == "" {
		link = "unknown"
	}
	lines := []string{
		"Usage monitor     " + monitor,
		"HTTPS relay       " + relay,
	}
	switch {
	case d.relay.Status == "unknown":
		lines = append(lines, "Cannot verify relay. Run zai status relay.")
	case d.relay.Proxy:
		lines = append(lines, fmt.Sprintf("Proxy active requests %d", d.relay.ActiveRequests))
	case d.relay.Status == "running" || d.relay.Status == "stopping":
		lines = append(lines, fmt.Sprintf("Relay clients %d   Active requests %d", d.relay.Clients, d.relay.ActiveRequests))
	}
	lines = append(lines, d.watchStatus(), "Codex daemon      "+daemon)
	if counts := d.daemon.Threads; counts != nil {
		lines = append(lines, fmt.Sprintf("Loaded threads %d   Active %d   Waiting %d", counts.Loaded, counts.Active, counts.Waiting))
	}
	lines = append(lines,
		"Legacy HTTP proxy "+legacy,
		"config.toml       "+link,
		"Automatic startup "+startupLabel(d.autoStart))
	if d.monitorFailed {
		lines = append(lines, "A scheduled check failed. Review profile health.")
	}
	if d.relay.Proxy {
		lines = append(lines, "Unlink config.toml before stopping the proxy.")
	} else {
		lines = append(lines, "Switches affect all relay sessions. Close attached clients before stopping the relay.")
	}
	return append(lines, "Local redraw every "+redrawIntervals[d.redraw].String()+" does not check usage.")
}
