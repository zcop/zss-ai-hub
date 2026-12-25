package tui

import (
	"fmt"
	"regexp"
	"strings"
)

var sgrStyle = regexp.MustCompile("\x1b\\[[0-9;]+m")

type barEntry struct {
	x             int
	key           byte
	prefix, title string
}

// Keep menu hit targets fixed when the opener changes to Close or Back.
// At narrow sizes drop key labels before dropping entire tabs.
func (d *dashboard) barEntries(width int) []barEntry {
	opener := barEntry{key: '\t', prefix: "Tab", title: "Menu"}
	active := menuTab(d.panel.kind)
	if len(menus[d.panel.kind]) != 0 {
		opener = barEntry{key: 27, prefix: "Esc", title: "Close"}
		if active != d.panel.kind {
			opener.title = "Back"
		}
	}
	if active != keyF2 && active != keyF3 {
		active = keyF5
	}
	for level := 0; ; level++ {
		entries := []barEntry{opener}
		for i, key := range menuTabs {
			if level >= 4 || level == 3 && active != key {
				continue
			}
			prefix := []string{"F2", "F3", "F5"}[i]
			if level == 2 {
				prefix = ""
			}
			entries = append(entries, barEntry{key: key, prefix: prefix, title: titles[key]})
		}
		entries = append(entries, barEntry{key: keyF1, prefix: "F1", title: "Help"}, barEntry{key: 'Q', prefix: "Q", title: "Exit"})
		x, gap := 0, 1
		if level == 0 {
			gap = 2
		}
		for i := range entries {
			entry := &entries[i]
			if entry.prefix != "" {
				if level == 0 {
					entry.prefix = "[" + entry.prefix + "]"
				}
				entry.prefix += " "
			}
			entry.x = x
			x += len(entry.prefix) + len(entry.title) + gap
			if i == 0 {
				x = len("[Esc] Close ")
			}
		}
		if x-gap <= width || level == 4 {
			entries[len(entries)-1].x += width - (x - gap)
			return entries
		}
	}
}

func (d *dashboard) menuBar(width int) string {
	var line strings.Builder
	x := 0
	for _, entry := range d.barEntries(width) {
		line.WriteString(strings.Repeat(" ", max(0, entry.x-x)))
		label, title := "1;36", ""
		if len(menus[d.panel.kind]) > 0 && entry.key == menuTab(d.panel.kind) {
			label, title = "1;36;7", "1;7"
		}
		line.WriteString(d.paint(entry.prefix, label))
		line.WriteString(d.paint(entry.title, title))
		x = entry.x + len(entry.prefix) + len(entry.title)
	}
	return line.String()
}

func (d *dashboard) clickMenuBar(x int) operation {
	for _, entry := range d.barEntries(d.cols - 1) {
		if x >= entry.x && x < entry.x+len(entry.prefix)+len(entry.title) {
			return d.action(entry.key)
		}
	}
	d.panel = panel{}
	return nil
}

type dropdown struct {
	left, span, first, end int
	title                  string
}

func (d *dashboard) dropdown() dropdown {
	key := d.panel.kind
	first, end := d.menuRange(d.menuItems())
	m := dropdown{title: titles[key], first: first, end: end}
	for _, entry := range d.barEntries(d.cols - 1) {
		if entry.key == menuTab(key) {
			m.left = entry.x
		}
	}
	inner := 34
	if menuTab(key) == keyF5 {
		inner = 47
	}
	if p, ok := d.selected(); ok && key == keyF2 {
		const prefix = "Accounts / "
		inner = max(inner, len(prefix)+len(p.Name)+1)
		m.title = prefix + middle(p.Name, d.cols-5-len(prefix))
	}
	if d.panel.provider == agyID && (key == keyF3 || key == keyF4) {
		m.title = "AGY / " + m.title
	}
	m.span = min(d.cols-1, inner+3)
	m.left = min(m.left, d.cols-1-m.span)
	return m
}

func (d *dashboard) menuValue(key byte) string {
	if d.panel.kind == keyF5 {
		return ">"
	}
	switch key {
	case 'W', 'F', 'O', 'B':
		if _, p, _ := d.selectedSwitch(); p != nil {
			switch key {
			case 'W':
				return p.Mode
			case 'F':
				return strategyLabel(p.Strategy)
			case 'O':
				return p.DaemonPolicy
			case 'B':
				return startupLabel(!p.QuotaPaused)
			}
		}
	case '8':
		return startupLabel(d.autoStart)
	case 'X':
		return d.monitorLabel()
	case '2':
		if d.relay.Status == "unknown" || d.relay.Status == "stopping" {
			return "relay " + d.relay.Status
		}
		return "relay " + startupLabel(d.relay.Status == "running" && !d.relay.Proxy)
	case '4':
		return d.legacyProxyStatus()
	case '5':
		return d.proxyLink
	case 'S':
		return d.sortLabel()
	case 'T':
		return redrawIntervals[d.redraw].String()
	case 'H':
		if d.panel.provider == agyID {
			return "AGY"
		}
		return d.storage
	}
	return ""
}

func (d *dashboard) menuRow(entry item, width int, selected bool) string {
	if entry.key == 'P' && d.panel.action == clearPriority {
		entry.title = "Clear priority"
	}
	prefix := "  "
	if entry.key != 0 && d.panel.kind != keyF5 {
		key := string(entry.key)
		if entry.key == keyRefill {
			key = "Ctrl+R"
		} else if entry.key == startWeekly {
			key = "P"
		}
		prefix = " " + key + "  "
	}
	value := clean(d.menuValue(entry.key))
	if value != "" && len(value)+len(prefix)+10 <= width {
		value = " " + value + " "
	} else {
		value = ""
	}
	room := width - len(prefix) - len(value)
	if selected && !d.color {
		prefix = ">" + prefix[1:]
	}
	row := prefix + fmt.Sprintf("%-*s", room, clipped(entry.title, room)) + value
	if selected {
		return d.paint(row, "1;7")
	}
	return row
}

func (d *dashboard) dashboardFrame(lines []string, width int) string {
	if d.startupNotice != "" {
		// Leave the service status visible when auto-start runs on first open.
		row := len(lines) - 1
		if d.message != "" {
			row--
		}
		lines[row] = d.paint(clipped(d.startupNotice, width), "1;36")
	}
	v := d.panel
	menu := d.menuItems()
	if len(menu) == 0 {
		return strings.Join(lines, "\r\n")
	}
	m := d.dropdown()
	lines[len(lines)-2] = ""
	dimLines(lines[1:len(lines)-2], d.color)
	border := func(s string) string { return d.paint(s, "1;36") }
	title := " " + m.title + " "
	d.overlay(lines, 1, m.left, m.span, border("+"+padRule(title, m.span-2)+"+"))
	for i := m.first; i < m.end; i++ {
		row := d.menuRow(menu[i], m.span-2, i == v.offset)
		d.overlay(lines, 2+i-m.first, m.left, m.span, border("|")+row+border("|"))
	}
	position := ""
	if m.end-m.first < len(menu) {
		position = fmt.Sprintf(" %d-%d/%d ", m.first+1, m.end, len(menu))
	}
	d.overlay(lines, 2+m.end-m.first, m.left, m.span, border("+"+padRule(position, m.span-2)+"+"))
	entry := menu[v.offset]
	hint := entry.hint
	if entry.key == 'P' && v.action == clearPriority {
		hint = "Return this profile to normal rotation."
	}
	if v.kind == keyF6 && d.autoStart && (entry.key == 'X' || entry.key == '9') {
		hint = "Auto-start is on. Either service starts both."
	}
	if preview, _, _ := d.selectedSwitch(); entry.key == 'R' && preview.Candidate != "" {
		hint = "Switch to " + middle(preview.Candidate, width-11)
	}
	if 2+m.end-m.first < len(lines)-2 {
		lines[len(lines)-2] = d.paint(fit(width, "Up/Down move", "Enter choose", "Esc back"), "36")
	}
	lines[len(lines)-1] = d.paint(clipped(hint, width), "1")
	return strings.Join(lines, "\r\n")
}
