package tui

import (
	"context"
	"fmt"

	"zss.local/zai/internal/manager"
)

var presetChoices = [...]struct {
	id, name, description string
}{
	{"manual", "Manual", "Warn at 10%, switch on request"},
	{"balanced", "Balanced", "At 10%, wait for idle or relay"},
	{"aggressive", "Aggressive", "At 10%, allow daemon restart"},
}

type presetEditor struct {
	cursor, focus    int
	pending, preview *manager.PolicyPreset
	err              string
}

// The worker fills pending. Only the dashboard reads preview, after receiving
// the completion event. A canceled preview cannot reopen its dialog.
func (p *presetEditor) finishPreview(result string) {
	p.preview, p.pending = p.pending, nil
	p.err, p.focus = result, 1
}

func (d *dashboard) presetKey(key byte) operation {
	p := d.editor.preset
	if key == 27 || key == 'Q' || key == 'q' {
		d.editor, d.message = nil, "Setup canceled."
		return nil
	}
	if d.busy {
		return nil
	}
	if p.preview == nil {
		switch key {
		case keyUp, 'k':
			p.cursor = (p.cursor + len(presetChoices) - 1) % len(presetChoices)
		case keyDown, 'j':
			p.cursor = (p.cursor + 1) % len(presetChoices)
		case keyHome, keyPageUp:
			p.cursor = 0
		case keyEnd, keyPageDown:
			p.cursor = len(presetChoices) - 1
		case '\r', '\n':
			name, pending := presetChoices[p.cursor].id, new(manager.PolicyPreset)
			d.busy, p.pending = true, pending
			return func(ctx context.Context, m *manager.Manager) string {
				preview, err := m.ConfigurePreset(ctx, name, false)
				if err != nil {
					return "Could not preview this preset."
				}
				*pending = preview
				return ""
			}
		}
		return nil
	}
	if d.scrollDialog(key) {
		return nil
	}
	switch key {
	case '\t', keyBackTab, keyLeft, keyRight:
		p.focus = 1 - p.focus
	case '\r', '\n', ' ':
		d.editor = nil
		switch {
		case p.err != "":
			d.message = p.err
		case p.preview.BlockedReason != "":
			d.message = "Fix required items before applying the preset."
		case p.focus != 0:
			d.message = "Setup canceled."
		default:
			d.busy, d.policy, d.message = true, nil, "Applying preset..."
			name := p.preview.Preset
			return func(ctx context.Context, m *manager.Manager) string {
				applied, err := m.ConfigurePreset(ctx, name, true)
				if applied.BlockedReason == "need_two_enabled_profiles" {
					return "Enable at least two profiles before applying this preset."
				}
				if err != nil || !applied.Applied {
					return "Could not apply the failover preset."
				}
				return "Applied " + applied.Preset + " preset."
			}
		}
	}
	return nil
}

func (d *dashboard) presetView(width int) string {
	p := d.editor.preset
	if p.preview == nil {
		span := min(76, width)
		var lines []string
		for i, c := range presetChoices {
			style, mark := "", ""
			if i == p.cursor {
				style = "1;7"
				if !d.color {
					mark = " <"
				}
			}
			text := fmt.Sprintf("%-12s %s%s", c.name, c.description, mark)
			lines = append(lines, d.paint(fmt.Sprintf("%-*s", span-4, clipped(text, span-4)), style))
		}
		hint := "Up/Down choose   Enter review   Esc cancel"
		if d.busy {
			hint = "Checking preset...   Esc cancel"
		}
		return d.modal("Failover presets", lines, span, hint)
	}

	choice := presetChoices[p.cursor]
	preview := p.preview
	if p.err != "" {
		return d.dialog("Preset unavailable", []string{p.err}, []string{"Close"}, 0, "Enter or Esc close")
	}
	// Keep the reason or warning visible even on an eight-row terminal.
	var lines []string
	if preview.BlockedReason != "" {
		lines = append(lines, "Required - Enable at least two profiles.")
	}
	for _, warning := range preview.Warnings {
		lines = append(lines, "Warning - "+warning)
	}
	lines = append(lines,
		choice.name+" - "+choice.description,
		fmt.Sprintf("Switch mode %s | Quota policy ON", preview.Policy.Mode),
		fmt.Sprintf("Codex %g%% | Pools %g%% | Daemon %s", preview.Policy.Threshold, preview.Policy.PoolThreshold, preview.Policy.DaemonPolicy),
	)
	if preview.BlockedReason != "" {
		return d.dialog("Preset blocked", lines, []string{"Close"}, 0, "Enter or Esc close")
	}
	return d.dialog("Apply "+choice.name+" preset?", lines, []string{"Apply", "Cancel"}, p.focus, "Tab select   Enter confirm   Esc cancel")
}

func (d *dashboard) presetMouse(event mouseEvent, hit int) operation {
	p := d.editor.preset
	if d.busy {
		return nil
	}
	if event.button == 64 {
		return d.presetKey(keyUp)
	}
	if event.button == 65 {
		return d.presetKey(keyDown)
	}
	if p.preview != nil {
		if hit >= 0 {
			p.focus = hit
			return d.presetKey('\r')
		}
		return nil
	}
	span := min(76, d.cols-1)
	left := (d.cols - span) / 2
	start := (d.height-len(presetChoices)-3)/2 + 1
	row := event.y - start
	if event.x > left && event.x < left+span-1 && row >= 0 && row < len(presetChoices) {
		p.cursor = row
	}
	return nil
}
