package tui

import (
	"context"

	"zss.local/zai/internal/manager"
)

func (d *dashboard) updateWorkingSettings(key byte) operation {
	d.busy = true
	if key == captureWorking {
		d.message = "Capturing working login"
		return func(ctx context.Context, m *manager.Manager) string {
			p, err := m.CaptureWorkingLogin(ctx)
			if err != nil {
				return "Capture failed. Check the registered working login."
			}
			return "Captured working login for " + p.Name
		}
	}
	d.message = "Acknowledging daemon restart"
	return func(ctx context.Context, m *manager.Manager) string {
		if err := m.AcknowledgeWatchRestart(ctx); err != nil {
			return "Could not acknowledge the daemon restart."
		}
		return "Acknowledged daemon restart."
	}
}

func (d *dashboard) settingsHelp() []string {
	switch d.panel.kind {
	case panelPaths:
		return []string{
			"Manager directory  " + d.catalogRoot,
			"Credential storage  " + d.storage,
			"Working Codex home  " + d.workingHome,
			"Inspect storage with zai status codex --credentials.",
			"Set the working home with zai switch codex --home PATH.",
			"Set working storage with zai switch codex --storage file|keyring.",
		}
	case panelLaunchHelp:
		return []string{
			"zai launch codex --relay",
			"zai launch codex --relay -- --model MODEL",
			"zai launch codex --relay -- resume SESSION_ID",
			"zai launch codex --relay -- fork SESSION_ID",
			"zai status relay --check",
			"zai status relay --check-live",
		}
	}
	return nil
}
