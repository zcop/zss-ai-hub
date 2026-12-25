package tui

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"zss.local/zai/internal/manager"
)

// Freeze the available names while the picker is open. Background refreshes
// and profile filters must never change which pool the cursor is pointing at.
type poolPicker struct {
	names           []string
	selected        map[string]bool
	cursor, longest int
}

func newPoolPicker(profiles []manager.Profile, saved, draft string, defaults ...string) *poolPicker {
	p := &poolPicker{selected: make(map[string]bool)}
	for _, name := range defaults {
		p.selected[name] = false
	}
	for _, profile := range profiles {
		if profile.Quota == nil {
			continue
		}
		for _, window := range profile.Quota.Windows {
			if quotaLabel.MatchString(window.Pool) {
				p.selected[window.Pool] = false
			}
		}
	}
	// Retain saved IDs even after clearing the draft or losing a cached
	// reading. A manually typed ID can also precede its first observation.
	for name := range strings.SplitSeq(saved, ",") {
		if quotaLabel.MatchString(name) {
			p.selected[name] = false
		}
	}
	for name := range strings.SplitSeq(draft, ",") {
		if quotaLabel.MatchString(name) {
			p.selected[name] = true
		}
	}
	p.names = slices.Sorted(maps.Keys(p.selected))
	for _, name := range p.names {
		p.longest = max(p.longest, len(name))
	}
	return p
}

func (e *policyEditor) poolKey(key byte, width, rows int) {
	p := e.picker
	if key == 27 {
		e.picker = nil
		return
	}
	if len(p.names) == 0 {
		if key == 'L' || key == 'l' {
			e.picker = nil
			e.advancedKey('L')
		}
		return
	}
	switch key {
	case keyUp, 'k':
		p.cursor = (p.cursor + len(p.names) - 1) % len(p.names)
	case keyDown, 'j':
		p.cursor = (p.cursor + 1) % len(p.names)
	case keyHome:
		p.cursor = 0
	case keyEnd:
		p.cursor = len(p.names) - 1
	case keyPageUp, keyPageDown:
		page := e.poolLayout(width, rows).page
		if key == keyPageUp {
			p.cursor = max(0, p.cursor-page)
		} else {
			p.cursor = min(len(p.names)-1, p.cursor+page)
		}
	case ' ':
		p.toggle()
	case 'a', 'A', 'c', 'C':
		for _, name := range p.names {
			p.selected[name] = key == 'a' || key == 'A'
		}
	case '\r', '\n':
		e.draft.Pools = p.selection()
		e.picker = nil
	}
}

func (p *poolPicker) toggle() {
	name := p.names[p.cursor]
	p.selected[name] = !p.selected[name]
}

func (p *poolPicker) selection() string {
	var selected []string
	for _, name := range p.names {
		if p.selected[name] {
			selected = append(selected, name)
		}
	}
	return strings.Join(selected, ",")
}

type poolLayout struct {
	span, first, page, step int
	left, start, head       int
}

// Use the same geometry for drawing, keyboard paging and hit testing. Long
// IDs use a second line so similar names can still be distinguished.
func (e *policyEditor) poolLayout(width, rows int) poolLayout {
	p := e.picker
	span := min(76, width)
	head := 2
	if e.advanced {
		head = 1
	} else if e.provider == agyID && (rows >= 9 || len(p.names) <= 2) {
		head = 3
	}
	step := 1
	if p.longest > span-10 {
		step = 2
	}
	page := min(len(p.names), max(1, (rows-head-3)/step))
	first := max(0, min(p.cursor-page/2, len(p.names)-page))
	top := (rows - head - page*step - 3) / 2
	return poolLayout{span, first, page, step, (width + 1 - span) / 2, top + head + 1, head}
}

func (d *dashboard) poolMouse(event mouseEvent) {
	e := d.editor
	p := e.picker
	if len(p.names) == 0 {
		return
	}
	switch event.button {
	case 64:
		d.policyKey(keyUp)
	case 65:
		d.policyKey(keyDown)
	case 0:
		l := e.poolLayout(d.cols-1, d.height)
		x, y := event.x-l.left, event.y-l.start
		if x <= 0 || x >= l.span-1 || y < 0 || y >= l.page*l.step {
			return
		}
		p.cursor = l.first + y/l.step
		if y%l.step == 0 && x >= 2 && x < 5 {
			d.policyKey(' ')
		}
	}
}

func (d *dashboard) poolView(width, rows int) string {
	e := d.editor
	p := e.picker
	l := e.poolLayout(width, rows)
	if len(p.names) == 0 {
		line := fmt.Sprintf("%-*s", l.span-4, "No saved or reported pool IDs.")
		return d.modal("Quota pools", []string{line}, l.span, "L type pool IDs   Esc back")
	}
	title, lines, hint := e.poolHeading(l)
	for i := l.first; i < l.first+l.page; i++ {
		name := p.names[i]
		box, style, mark := "[ ] ", "", ""
		if p.selected[name] {
			box, style = "[x] ", "32"
		}
		if e.provider == agyID {
			name = agyFamilyLabel(name)
		}
		if i == p.cursor {
			style = "1;7"
			if !d.color {
				mark = " <"
			}
		}
		split := min(l.span-10, len(name))
		lines = append(lines, d.paint(fmt.Sprintf("%-*s", l.span-4, box+name[:split]+mark), style))
		if l.step == 2 {
			lines = append(lines, d.paint(fmt.Sprintf("%-*s", l.span-4, "    "+name[split:]), style))
		}
	}
	return d.modal(title, lines, l.span, hint)
}

func (e *policyEditor) poolHeading(l poolLayout) (string, []string, string) {
	p := e.draft
	n := len(e.picker.names)
	position := fmt.Sprintf("%d-%d/%d", l.first+1, l.first+l.page, n)
	line := func(text string) string {
		return fmt.Sprintf("%-*s", l.span-4, clipped(text, l.span-4))
	}
	if e.advanced {
		title := "Quota pools"
		if p.QuotaPaused {
			title = "Quota pools / Quota rules paused"
		}
		count := 0
		for _, on := range e.picker.selected {
			if on {
				count++
			}
		}
		summary := fmt.Sprintf("%d selected   Rows %s", count, position)
		return title, []string{line(summary)}, "Space toggle  A all  C clear  Enter apply  Esc"
	}

	state, toggle := "ON", "pause"
	if p.QuotaPaused {
		state, toggle = "PAUSED", "resume"
	}
	title := "Quota policy / " + state + "  W " + p.Mode + "  B " + toggle
	threshold, source := p.Threshold, "Codex family"
	if p.Pools != "" {
		threshold, source = p.PoolThreshold, "M match "+strings.ToUpper(p.Match)
	}
	age := fmt.Sprintf("%ds", p.MaxAgeSeconds)
	if p.MaxAgeSeconds%60 == 0 {
		age = fmt.Sprintf("%dm", p.MaxAgeSeconds/60)
	}
	if e.provider == agyID {
		title = "AGY pools / " + state + "   Tab families"
		first := "No pools. Use the selected family's limits."
		if p.Pools != "" {
			first = fmt.Sprintf("%s  +/- 5h and weekly %g%%", source, threshold)
		}
		second := fmt.Sprintf("[/] max age %s  T seconds  %s", age, position)
		lines := []string{line(first), line(second)}
		if l.head == 3 {
			trigger := "Select a pool to set a shared threshold."
			if p.Pools != "" {
				trigger = agyPoolTrigger(p)
			}
			lines = append(lines, line(trigger))
		}
		return title, lines, "Space toggle  A all  C clear  S save  Esc cancel"
	}
	// Keep both thresholds visible before adding explanatory text.
	strategy := strategyLabel(p.Strategy)
	limits := fmt.Sprintf("  +/- 5h %g%%  Weekly 0%%", threshold)
	first := "P next " + strategy
	if description := " (" + strategyDescription(strategy) + ")"; len(first+description+limits) <= l.span-4 {
		first += description
	}
	first += limits
	last := "Tab advanced"
	if n > l.page {
		last = position
	}
	second := fmt.Sprintf("%s  [/] max age %s  %s", source, age, last)
	return title, []string{line(first), line(second)}, "Space toggle  A all  C clear  S save  Esc cancel"
}

// Older catalogs may still use the equivalent round-robin spelling.
func strategyLabel(strategy string) string {
	if strategy == "round-robin" {
		return "flat"
	}
	return strategy
}

func strategyDescription(strategy string) string {
	switch strategy {
	case "flat":
		return "sequential list"
	case "smart":
		return "equalize weekly"
	default:
		return "unknown"
	}
}
