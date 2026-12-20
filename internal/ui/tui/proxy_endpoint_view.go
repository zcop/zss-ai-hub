package tui

import (
	"fmt"
	"strconv"
	"strings"

	"zss.local/zai/internal/manager"
)

func proxyPolicyValue(p manager.ProxyEndpoint, field proxyField) (string, string) {
	switch field {
	case proxyPool:
		return "Pool", p.Pool
	case proxySeats:
		if p.Pool == "dynamic" {
			return "Profile seats", "-"
		}
		return "Profile seats", strconv.Itoa(p.Seats)
	case proxyConcurrent:
		return "Concurrent", proxyConcurrency(p.MaxConcurrent)
	default:
		if p.Enabled {
			return "Enabled", "Yes"
		}
		return "Enabled", "No"
	}
}

func (e *proxyEndpointEditor) note() string {
	switch {
	case !e.draft.Enabled:
		return "Disabled. Required routes never go direct."
	case e.draft.Pool == "auto-fill":
		return "Waiting profiles can fill free seats on save."
	case e.draft.Pool == "dynamic":
		return "Dynamic requests share this proxy without seats."
	default:
		return "Only assigned profiles can use this proxy."
	}
}

func (d *dashboard) proxyEndpointView(span int) string {
	v := d.panel.proxies
	e := v.editor
	if e.review {
		return d.proxyEndpointReview(span)
	}
	width := span - 4
	fields := e.fields()
	room := min(len(fields), d.height-5)
	v.first = max(0, e.focus-room+1)
	lines := []string{middle(e.original.URL, width)}
	if v.message != "" {
		lines[0] = d.paint(clipped(v.message, width), "1;33")
	}
	if d.height >= 11 {
		lines = append(lines, d.paint(clipped(e.note(), width), "2"))
	}
	v.rowTop = len(lines) + 1
	for i := v.first; i < v.first+room; i++ {
		label, value := proxyPolicyValue(e.draft, fields[i])
		mark, style := "  ", ""
		if i == e.focus {
			mark, style = "> ", "1;7"
		}
		lines = append(lines, d.paint(fmt.Sprintf("%s%-18s%-*s", mark, label, width-20, "< "+value+" >"), style))
	}
	if extra := d.height - 4 - len(lines); extra > 0 && e.original.Pool != "dynamic" {
		lines = append(lines, d.proxyMembers(width, extra)...)
	}
	return d.proxyModal("Proxy policy / "+e.original.Name, lines, span, []string{"Review", "Cancel"}, 0,
		proxyFieldHint(fields[e.focus]))
}

func (d *dashboard) proxyMembers(width, room int) []string {
	v := d.panel.proxies
	var names []string
	for _, profile := range v.profiles {
		if profile.Proxy == v.editor.original.Name {
			names = append(names, profile.Profile)
		}
	}
	if len(names) == 0 {
		return []string{"No assigned profiles."}
	}
	heading := fmt.Sprintf("Assigned profiles (%d)", len(names))
	if room == 1 {
		return []string{clipped(heading+"  "+strings.Join(names, ", "), width)}
	}
	members := wrapped([]string{strings.Join(names, ", ")}, width)
	page := min(room-1, len(members))
	start := d.proxyScroll(len(members), page)
	if len(members) > page {
		heading += fmt.Sprintf("   PgUp/PgDn %d-%d/%d", start+1, start+page, len(members))
	}
	return append([]string{d.paint(clipped(heading, width), "1;36")}, members[start:start+page]...)
}

func (d *dashboard) proxyEndpointReview(span int) string {
	v := d.panel.proxies
	e := v.editor
	width := span - 4
	var lines []string
	if d.height >= 10 {
		lines = append(lines, middle(e.original.URL, width))
	}
	for _, field := range e.fields() {
		label, value := proxyPolicyValue(e.draft, field)
		_, previous := proxyPolicyValue(e.original, field)
		if previous != value {
			lines = append(lines, fmt.Sprintf("%-16s%-10s -> %s", label, previous, value))
		}
	}
	if len(lines) < d.height-4 {
		lines = append(lines, d.paint(clipped(e.note(), width), "33"))
	}
	return d.proxyModal("Review policy / "+e.original.Name, lines, span, []string{"Save", "Cancel"}, v.button,
		"Tab select  Enter confirm  Esc edit")
}
