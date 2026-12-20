package tui

import (
	"context"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
)

const (
	moveMonitorHere byte = 0xf0 + iota
	startLegacy
	stopLegacy
	linkLegacy
	unlinkLegacy
)

// Translate the displayed shortcuts into specific actions, so a background
// status update cannot reverse a pending confirmation.
func (d *dashboard) serviceMenuAction(key byte) operation {
	if key == '2' {
		return d.showServiceStatus()
	}
	if d.busy {
		return nil
	}
	switch key {
	case '8':
		return d.changeService('6', d.autoStart)
	case '7', '9':
		return d.changeService(key, d.autoStart)
	case '0':
		d.confirmAction('8')
	case 'X':
		switch {
		case d.foreground.running():
			return d.changeService('1', d.autoStart)
		case d.monitor == "running" && d.monitorForeground:
			d.message = "Another dashboard owns monitoring. Move it to the background there with X."
		case d.monitor == "running":
			d.monitorHandoff = monitor.State{PID: d.monitorPID, Watch: d.monitorWatch}
			d.panel = panel{kind: panelConfirm, action: moveMonitorHere}
		case d.monitor == "stopped":
			d.confirmAction('X')
		default:
			d.message = "Cannot move the monitor. Press 2 for status."
		}
	case '3':
		d.confirmAction('3')
	case '4', '5':
		d.confirmLegacyProxy(key)
	}
	return nil
}

func serviceConfirmation(action byte) (string, string) {
	switch action {
	case moveMonitorHere:
		return "Move monitoring to this dashboard?", "Stop the shared monitor and continue scheduled checks in this dashboard. A background log watch ends with the shared monitor."
	case startLegacy:
		return "Start legacy HTTP proxy?", "For compatible older Codex clients only. The HTTPS relay and legacy proxy cannot run together."
	case stopLegacy:
		return "Stop legacy HTTP proxy?", "This affects clients sharing the proxy. Unlink config.toml first."
	case linkLegacy:
		return "Link legacy proxy?", "Set chatgpt_base_url in the working Codex config.toml. This can restart the standalone daemon."
	case unlinkLegacy:
		return "Unlink legacy proxy?", "Remove ZAI's chatgpt_base_url from the working Codex config.toml. This can restart the standalone daemon."
	}
	return "", ""
}

func (u *serviceUpdate) takeMonitor(ctx context.Context, m *manager.Manager, foreground *foregroundControl, expected monitor.State) string {
	if foreground == nil || foreground.running() {
		return "Cannot move monitoring to this dashboard."
	}
	state, err := monitor.StopBackground(ctx, m.Root(), expected)
	u.state.Monitor = state
	if err != nil || state.Status != "stopped" {
		return "Monitor changed or still stopping. Press 2 for status."
	}
	state, err = foreground.start(ctx, m)
	u.state.Monitor = state
	if err != nil || !foreground.running() {
		return "Could not take over monitoring. Press 2 for status."
	}
	return "Monitoring in this dashboard. X moves it to the background."
}
