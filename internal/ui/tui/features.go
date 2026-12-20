package tui

import (
	"context"
	"fmt"

	"zss.local/zai/internal/manager"
)

var featureNames = [...]string{"dashboard", "auto-refresh", "log-watch", "proxy", "weekly-start", "auto-start"}

type featureDraft struct {
	original, values [len(featureNames)]bool
}

func (d *dashboard) editFeatures() {
	f := d.features
	if f == nil {
		d.message = "Feature settings unavailable."
		return
	}
	draft := &featureDraft{original: [len(featureNames)]bool{f.Dashboard, f.AutoRefresh, f.LogWatch, f.Proxy, f.WeeklyStart, d.autoStart}}
	draft.values = draft.original
	d.panel = panel{kind: menuFeatures, features: draft}
}

func (d *dashboard) featureKey(key byte) operation {
	v := &d.panel
	const count = len(featureNames)
	switch key {
	case 27:
		d.panel = panel{}
		d.message = "Canceled feature changes."
	case keyHome, keyPageUp:
		v.offset = 0
	case keyEnd, keyPageDown:
		v.offset = count - 1
	case keyUp, 'k':
		v.offset = (v.offset + count - 1) % count
	case keyDown, 'j':
		v.offset = (v.offset + 1) % count
	case ' ':
		v.features.values[v.offset] = !v.features.values[v.offset]
	case 's', 'S', '\r', '\n':
		changes := map[string]bool{}
		for i, name := range featureNames {
			if v.features.original[i] != v.features.values[i] {
				changes[name] = v.features.values[i]
			}
		}
		d.panel = panel{}
		if len(changes) == 0 {
			d.message = "Features unchanged."
			return nil
		}
		d.busy, d.message = true, "Saving feature settings"
		return func(ctx context.Context, m *manager.Manager) string {
			if err := m.UpdateFeatures(ctx, changes); err != nil {
				return "Could not save feature settings."
			}
			if enabled, ok := changes["dashboard"]; ok && !enabled {
				return "Dashboard disabled. Reopen with zai enable features dashboard."
			}
			if enabled, ok := changes["auto-start"]; ok {
				return "Automatic startup " + startupLabel(enabled) + ". Running services unchanged."
			}
			return "Saved optional features."
		}
	}
	return nil
}

func (d *dashboard) featureView() string {
	span := min(d.cols-1, 76)
	var lines []string
	for i, name := range featureNames {
		if name == "weekly-start" {
			name += "  (ping full 5h profiles)"
		}
		if name == "auto-start" {
			name += "  (HTTPS relay + monitor)"
		}
		mark, style := "[ ] ", ""
		if d.panel.features.values[i] {
			mark, style = "[x] ", "32"
		}
		if i == d.panel.offset {
			style = "1;7"
			if !d.color {
				name += "  <"
			}
		}
		lines = append(lines, d.paint(fmt.Sprintf("%-*s", span-4, mark+name), style))
	}
	return d.modal("Optional features", lines, span, "Up/Down move  Space toggle  S save  Esc cancel")
}

func (d *dashboard) featureMouse(event mouseEvent) operation {
	if d.dialogHit(event) == -2 {
		return d.featureKey(27)
	}
	l := d.dialogLayout
	row := event.y - l.top - 1
	x := event.x - l.left
	if l.span != 0 && row >= 0 && row < len(featureNames) && x > 0 && x < l.span-1 {
		d.panel.offset = row
		if x >= 2 && x < 5 {
			return d.featureKey(' ')
		}
	}
	return nil
}
