package tui

import (
	"context"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/ui"
)

func (d *dashboard) intervalView(p manager.Profile, width int, now time.Time) string {
	provider := "Codex"
	if p.Provider == agyID {
		provider = "AGY"
	}
	lines := []string{d.paint("Z AI Hub / "+provider+" / Usage check interval", "1;36")}
	lines = append(lines, wrapped([]string{"Profile  " + p.Name}, width)...)
	lines = append(lines, "Current  "+ui.CheckInterval(p.RefreshInterval())+"    Default  "+ui.CheckInterval(manager.DefaultRefreshInterval))
	switch {
	case !p.Enabled:
		lines = append(lines, "Scheduled checks disabled for this profile.")
	case d.monitor != "" && d.monitor != "running":
		lines = append(lines, "Usage monitor  "+d.monitor)
	case p.CooldownUntil != nil && p.CooldownUntil.After(now):
		lines = append(lines, "On hold until  "+utcStamp(p.CooldownUntil))
	case p.Live != nil:
		lines = append(lines, "Next due  "+utcStamp(&p.Live.NextCheckAt))
	}
	hint := "Use 5m, 1h, 90s or default. Minimum 1m."
	if d.panel.action != 0 {
		hint = d.paint("Enter a whole-second interval of at least 1m.", "1;33")
	}
	lines = append(lines, hint, "New interval  "+d.panel.text+"|", d.paint("Enter save   Backspace edit   Esc cancel", "36"))
	return strings.Join(lines, "\r\n")
}

func (d *dashboard) intervalKey(key byte) operation {
	v := &d.panel
	switch key {
	case 27:
		d.panel = panel{}
	case 8, 127:
		if v.text != "" {
			v.text = v.text[:len(v.text)-1]
		}
		v.action = 0
	case '\r', '\n':
		interval, err := manager.ParseRefreshInterval(v.text)
		if err != nil {
			v.action = '!'
			return nil
		}
		id, provider := v.id, v.provider
		d.panel = panel{}
		d.busy, d.message = true, "Saving usage check interval"
		return d.profileAction(provider, func(ctx context.Context, m *manager.Manager) string {
			p, err := m.SetRefreshIntervalByID(ctx, id, interval)
			if err != nil {
				return "Could not save the interval. Check the profile."
			}
			return "Check interval for " + middle(p.Name, 16) + "  " + ui.CheckInterval(p.RefreshInterval())
		})
	default:
		if key >= ' ' && key <= '~' && len(v.text) < 30 {
			v.text += string(key)
			v.action = 0
		}
	}
	return nil
}
