package tui

import (
	"fmt"
	"strconv"
	"strings"
)

func proxyConcurrency(limit int) string {
	if limit == 0 {
		return "Unlimited"
	}
	return strconv.Itoa(limit)
}

func proxyFieldHint(field proxyField) string {
	if field == proxyConcurrent {
		return "0 Unlimited  1-1024 requests  Enter review"
	}
	return "Tab move  Left/Right change  Enter review  Esc back"
}

func (d *dashboard) proxyView(width int) string {
	v := d.panel.proxies
	span := min(120, width-1)
	inner := span - 4
	if v.preview != nil {
		return d.proxyReviewView(span)
	}
	if v.form != nil {
		return d.proxyFormView(min(span, 76))
	}
	switch {
	case v.editor != nil:
		return d.proxyEndpointView(span)
	case v.routing != nil:
		return d.proxyRouteView(span)
	case v.failover != "":
		return d.proxyFailoverView(span)
	case v.showProfiles || v.tab == proxyTabRoutes:
		v.showProfiles = true
		return d.proxyProfilesView(span)
	case v.tab == proxyTabHealth:
		return d.proxyHealthView(span)
	case v.tab == proxyTabPolicy:
		return d.proxyPolicyView(span)
	}
	title := titles[panelProxies] + " / " + proxyTabName(v.tab)
	if len(v.profiles) > 0 {
		title += " / " + v.profiles[v.profile].Profile
	}
	summary := fmt.Sprintf("%d saved", len(v.endpoints))
	if v.defaultMode != "" {
		label := "New profiles"
		if inner < 54 {
			label = "New"
		}
		summary += "  " + label + " " + v.defaultMode
	}
	if d.policy != nil && d.policy.ProxyFailover != "" {
		summary += "  Failover " + d.policy.ProxyFailover
		if d.policy.ProxyFallback != "" {
			summary += "  Fallback " + d.policy.ProxyFallback
		}
	}
	if v.message != "" {
		summary = v.message
	}
	lines := []string{d.proxyTabs(proxyTabOverview, inner), clipped(summary, inner)}
	if len(v.endpoints) == 0 {
		if !d.busy && v.message == "" {
			lines = append(lines, "No outbound proxies configured.")
		}
		lines = append(lines, "Add one proxy or import a list.")
	} else {
		room := min(len(v.endpoints), d.height-6)
		start := d.proxyPage(len(v.endpoints), room, v.index, 3)
		lines = append(lines, d.paint("  "+proxyTableRow(inner-2, "NAME", "ENDPOINT", "AUTH", "POOL", "SEATS", "CONCURRENT", "STATE"), "1;36"))
		for i := start; i < start+room; i++ {
			e := v.endpoints[i]
			state := strings.Title(e.Status)
			if state == "" {
				state = "Unknown"
			}
			seats := fmt.Sprintf("%d/%d", e.Members, e.Seats)
			if e.Pool == "dynamic" {
				seats = "-"
			}
			row := proxyTableRow(inner-2, e.Name, e.URL, authLabel(e.HasCredentials), e.Pool, seats, proxyConcurrency(e.MaxConcurrent), state)
			lines = append(lines, d.proxyRow(inner, row, i == v.index))
		}
		if room < len(v.endpoints) {
			title += fmt.Sprintf("  %d/%d", v.index+1, len(v.endpoints))
		}
	}
	if len(v.profiles) > 0 && len(lines) < d.height-4 {
		p := v.profiles[v.profile]
		status := ""
		if p.Mode != "direct" {
			status = proxyRouteStatus(p.ProxyAssignment)
		}
		lines = append(lines, d.paint(fit(inner, "Routing  "+middle(proxyRouteLabel(p.ProxyAssignment), inner-9), status), "1"))
	}
	if len(lines) < d.height-4 && len(v.endpoints) != 0 {
		lines = append(lines, d.paint("E edits limits. P assigns profiles.", "2"))
	}
	if len(lines) < d.height-4 && inner >= 60 && len(v.endpoints) == 0 {
		lines = append(lines, d.paint("Inspect a route with zai proxy status PROFILE", "2"))
	}
	buttons := []string{"A Add", "I File", "V Paste", "E Edit", "P Profiles", "D Default", "F Failover", "C Check"}
	hint := "Up/Down select   Tab action   R reload   Esc close"
	switch {
	case inner < 72:
		buttons = []string{"A", "I", "V", "E", "P", "D", "F", "C"}
		hint = "F Failover  C Check  A/I/V add  E edit"
	case inner < 87:
		buttons[0], buttons[1], buttons[2] = "A", "I", "V"
		hint = "A Add   I File   V Paste   Tab action   R reload   Esc close"
	}
	return d.proxyModal(title, lines, span, buttons, v.button, hint)
}

// Associate the visible rows with the current mouse hit targets.
func (d *dashboard) proxyPage(count, room, cursor, top int) int {
	v := d.panel.proxies
	v.first = max(0, min(cursor-room/2, count-room))
	v.rowTop, d.dialogLayout.page = top, room
	return v.first
}

func (d *dashboard) proxyRow(width int, text string, selected bool) string {
	row := fmt.Sprintf("%-*s", width-2, clipped(text, width-2))
	if selected {
		return d.paint("> "+row, "1;7")
	}
	return "  " + row
}

func authLabel(hasCredentials bool) string {
	if hasCredentials {
		return "Yes"
	}
	return "No"
}

func proxyTableRow(width int, name, endpoint, auth, pool, seats, concurrent, state string) string {
	end := fmt.Sprintf(" %-4s %-7s", auth, state)
	if width >= 65 {
		end = fmt.Sprintf("  %-4s  %-9s  %-7s", auth, pool, clipped(seats, 7))
		if width >= 83 {
			end += fmt.Sprintf("  %-10s", concurrent)
		}
		end += fmt.Sprintf("  %-7s", state)
	}
	nameWidth := min(16, max(9, width-len(end)-31))
	addressWidth := width - nameWidth - len(end) - 2
	return fmt.Sprintf("%-*s  %-*s%s", nameWidth, middle(name, nameWidth), addressWidth, middle(endpoint, addressWidth), end)
}

func (d *dashboard) proxyScroll(count, room int) int {
	d.dialogLayout.page = room
	d.panel.scroll = min(max(0, d.panel.scroll), count-room)
	return d.panel.scroll
}

func (d *dashboard) proxyModal(title string, lines []string, span int, buttons []string, focus int, hint string) string {
	v := d.panel.proxies
	page := d.dialogLayout.page
	top := (d.height - len(lines) - 4) / 2
	row, hits := d.dialogButtons(span, top+len(lines)+1, buttons, focus)
	frame := d.modal(title, append(lines, row), span, hint)
	d.dialogLayout.page, d.dialogLayout.buttons = page, hits
	v.rendered = !d.busy
	return frame
}

func (d *dashboard) proxyReviewView(span int) string {
	v := d.panel.proxies
	p := v.preview
	opts := v.form.options
	width := span - 4
	lines := []string{d.paint(fmt.Sprintf("New %d   Duplicate %d   Invalid %d", p.New, p.Duplicates, p.Invalid), "1")}
	if d.height >= 10 {
		policy := opts.Pool
		if opts.Pool != "dynamic" {
			policy += fmt.Sprintf("   Seats %d", opts.Seats)
		}
		policy += "   Concurrent " + proxyConcurrency(opts.MaxConcurrent)
		if len("Pool ")+len(policy) <= width {
			policy = "Pool " + policy
		}
		lines = append(lines, policy)
	}
	if d.height >= 12 {
		note := "Only new entries will be saved."
		if opts.Pool == "auto-fill" {
			note = "Waiting profiles can take seats on save."
		}
		lines = append(lines, d.paint(clipped(note, width), "33"))
	}
	room := min(len(p.Rows), d.height-5-len(lines))
	first := d.proxyScroll(len(p.Rows), room)
	title := "Review proxies"
	if room < len(p.Rows) {
		title += fmt.Sprintf("  %d-%d/%d", first+1, first+room, len(p.Rows))
	}
	nameWidth := min(16, max(9, width-56))
	col := func(line, name, url, auth, status string) string {
		if width < 63 {
			return fmt.Sprintf("%4s %-*s %-4s %s", line, width-20, middle(url, width-20), auth, status)
		}
		addressWidth := width - nameWidth - 25
		return fmt.Sprintf("%4s  %-*s  %-*s  %-4s  %s", line, nameWidth, middle(name, nameWidth),
			addressWidth, middle(url, addressWidth), auth, status)
	}
	lines = append(lines, d.paint(col("LINE", "NAME", "ENDPOINT", "AUTH", "RESULT"), "1;36"))
	for _, item := range p.Rows[first : first+room] {
		number := fmt.Sprint(item.Line)
		if item.URL == "" {
			lines = append(lines, d.paint(clipped(fmt.Sprintf("%4s  Invalid  %s", number, item.Problem), width), "33"))
			continue
		}
		status, style := "New", "32"
		if item.Problem != "" {
			status, style = item.Problem, "33"
		}
		lines = append(lines, d.paint(col(number, item.Name, item.URL, authLabel(item.HasCredentials), status), style))
	}
	save := fmt.Sprintf("Save %d", p.New)
	if p.New == 0 {
		save = "Back"
	}
	if d.busy {
		lines[0] = v.message
	}
	return d.proxyModal(title, lines, span, []string{save, "Cancel"}, v.button,
		"Tab select  Enter confirm  Esc edit  Arrows scroll")
}

func (d *dashboard) proxyFormView(span int) string {
	v := d.panel.proxies
	f := v.form
	width := span - 4
	title, label := "Add proxy", "Proxy"
	instruction := "IP:port or IP:port user:password"
	if f.source == 'V' {
		title, label = "Paste proxy list", "List"
		instruction = "Paste here with Ctrl+Shift+V or Cmd+V."
	} else if f.source == 'I' {
		title, label = "Import proxy file", "File path"
		instruction = "Enter a file path on this machine."
	}
	input := "Type or paste here"
	switch {
	case f.overflow:
		input = "Too large. Press Ctrl+U."
	case len(f.data) != 0 && f.source == 'I':
		input = string(f.data)
	case len(f.data) != 0:
		input = fmt.Sprintf("%d bytes (hidden)", len(f.data))
	}
	fields := f.fields()
	room := min(len(fields), d.height-5)
	first := max(0, min(f.focus-room+1, len(fields)-room))
	v.first = first
	lines := []string{clipped(instruction, width)}
	if d.height >= 13 {
		lines = append(lines, clipped("Bare addresses use the default protocol.", width))
		if f.source != 'A' {
			lines = append(lines, "IP:port [user:password]   One per line")
		}
		lines = append(lines, "")
	}
	if v.message != "" {
		lines[0] = d.paint(clipped(v.message, width), "1;33")
	}
	v.rowTop = len(lines) + 1
	for i := first; i < first+room; i++ {
		var key, value string
		switch fields[i] {
		case proxyInput:
			key, value = label, input
		case proxyName:
			key, value = "Name", f.options.Name
			if value == "" {
				value = "Automatic"
			}
		case proxyScheme:
			key, value = "Default protocol", "< "+strings.ToUpper(f.options.Scheme)+" >"
		case proxyPool:
			key, value = "Pool", "< "+f.options.Pool+" >"
		case proxySeats:
			key, value = "Profile seats", fmt.Sprintf("< %d >", f.options.Seats)
		case proxyConcurrent:
			key, value = "Concurrent", "< "+proxyConcurrency(f.options.MaxConcurrent)+" >"
		}
		mark, style := "  ", ""
		if i == f.focus {
			mark, style = "> ", "1;7"
		}
		lines = append(lines, d.paint(fmt.Sprintf("%s%-18s%-*s", mark, key, width-20, middle(value, width-20)), style))
	}
	hint := proxyFieldHint(fields[f.focus])
	if f.focus == 0 {
		hint = "Tab options  Enter review  Ctrl+U clear  Esc back"
		if f.source == 'V' && !f.pasted {
			hint = "Tab options  Ctrl+R review  Ctrl+U clear  Esc back"
		}
	}
	return d.proxyModal(title, lines, span, []string{"Review", "Cancel"}, 0, hint)
}

func (d *dashboard) proxyMouse(event mouseEvent) operation {
	v := d.panel.proxies
	button := d.dialogHit(event)
	if button == -2 {
		return d.proxyKey(27)
	}
	if !v.rendered || d.busy {
		return nil
	}
	if event.button == 64 {
		return d.proxyKey(keyUp)
	}
	if event.button == 65 {
		return d.proxyKey(keyDown)
	}
	if v.editor != nil {
		return d.proxyEndpointMouse(event, button)
	}
	if v.routing != nil || v.showProfiles {
		return d.proxyRouteMouse(event, button)
	}
	if v.form == nil && v.failover == "" && button == -1 && len(v.endpoints) > 0 {
		if i, ok := d.proxyHit(event); ok {
			v.index, v.button, v.message = i, 3, ""
		}
		return nil
	}
	if v.form != nil && v.preview == nil {
		switch button {
		case 0:
			return d.reviewProxies()
		case 1:
			return d.proxyKey(27)
		}
		l := d.dialogLayout
		i := event.y - l.top - v.rowTop
		if i >= 0 && i < min(len(v.form.fields()), d.height-5) && event.x > l.left && event.x < l.left+l.span-1 {
			v.form.focus, v.form.number = v.first+i, false
			if event.x >= l.left+22 {
				if event.x == l.left+22 {
					return d.proxyKey(keyLeft)
				}
				return d.proxyKey(keyRight)
			}
		}
	} else if button >= 0 {
		v.button = button
		return d.proxyKey('\r')
	}
	return nil
}

func (d *dashboard) proxyHit(event mouseEvent) (int, bool) {
	v, l := d.panel.proxies, d.dialogLayout
	i := event.y - l.top - v.rowTop
	return v.first + i, i >= 0 && i < l.page && event.x > l.left && event.x < l.left+l.span-1
}
