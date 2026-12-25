package tui

import (
	"fmt"
	"strings"
	"time"
)

func (d *dashboard) panelView(width int, now time.Time) string {
	v := &d.panel
	p, _ := d.selected()
	switch v.kind {
	case keyF1:
		return d.helpView()
	case panelConfirm:
		return d.confirmView()
	case panelRefill:
		return d.refillView(width, now)
	case panelProxies:
		return d.proxyView(width)
	case panelExit:
		return d.exitView()
	case panelRename:
		return d.prompt("Rename Profile", "New profile name", v.text)
	case panelInterval:
		return d.intervalView(p, width, now)
	case panelHistory:
		return d.historyView(width)
	case menuFeatures:
		return d.featureView()
	}
	title := titles[v.kind]
	if v.kind == panelDetails {
		title = pages[d.page]
	}
	if v.kind == panelPreview && p.Provider == agyID {
		title += " / " + agyFamilyLabel(d.agyFamily())
	}
	if v.id != "" {
		title += " / " + p.Name
	}
	body := d.panelLines(p, now, min(width, 76)-4)
	if v.kind == panelQuota {
		return d.dialog(title, body, []string{"Refresh", "Close"}, 1-v.offset, "Tab select   Enter choose   R refresh   Esc close")
	}
	hint := "Enter or Esc close"
	if v.kind == panelDetails {
		hint = "Left/Right page   Up/Down scroll   Esc close"
	}
	return d.dialog(title, body, []string{"Close"}, 0, hint)
}

// The wide event table has its own fixed header and compact page controls.
func (d *dashboard) historyView(width int) string {
	v := &d.panel
	lines := []string{d.paint(titles[v.kind], "1;36"), "Last 50 changes, newest first (UTC)"}
	body := wrapped(v.historyLines(width), width)
	room := d.height - 4
	d.dialogLayout.page = room
	v.offset = min(v.offset, max(0, len(body)-room))
	v.scroll = v.offset
	end := min(v.offset+room, len(body))
	lines = append(lines, body[v.offset:end]...)
	for len(lines) < d.height-2 {
		lines = append(lines, "")
	}
	position := ""
	if len(body) > room {
		position = fmt.Sprintf("Lines %d-%d/%d", v.offset+1, end, len(body))
	}
	return strings.Join(append(lines, position, "Up/Down scroll   PgUp/PgDn page   Esc close"), "\r\n")
}
