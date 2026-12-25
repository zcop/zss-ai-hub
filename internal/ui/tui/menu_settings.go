package tui

import (
	"context"

	"zss.local/zai/internal/manager"
)

func (d *dashboard) updateWorkingSettings(key byte) operation {
	if p, ok := d.selected(); key == captureWorking && ok && p.Provider == agyID {
		d.message = "AGY logins are stored in private homes."
		return nil
	}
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
		if p, ok := d.selected(); ok && p.Provider == agyID {
			return []string{
				"Manager directory  " + d.catalogRoot,
				"AGY credentials stay in a private home for each profile.",
				"Use I to import a saved .gemini folder.",
				"Shared history gives the worker read and write access to native AGY chats.",
			}
		}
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
