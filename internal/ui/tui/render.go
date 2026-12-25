package tui

import (
	"fmt"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/ui"
)

const (
	minCols       = 51
	minRows       = 8
	detailsHeight = 16
)

func window(p manager.Profile, kind string) manager.QuotaWindow {
	if p.Quota != nil {
		for _, w := range p.Quota.Windows {
			if w.Pool == p.PrimaryFamily() && w.Window == kind {
				return w
			}
		}
	}
	return manager.QuotaWindow{}
}

func percent(value *float64) string {
	switch {
	case value == nil:
		return "-"
	case *value > 0 && *value < 1:
		return "<1%"
	default:
		return fmt.Sprintf("%d%%", int(*value))
	}
}

func interval(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d > 0 && d < time.Second:
		return "<1s"
	default:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	}
}

func due(t *time.Time, now time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	if !t.After(now) {
		return "due"
	}
	return interval(t.Sub(now))
}

// Both reset windows use total hours, including multi-day weekly countdowns.
func resetCountdown(reset *time.Time, now time.Time) string {
	if reset == nil || reset.IsZero() {
		return "-"
	}
	left := reset.Sub(now)
	switch {
	case left <= 0:
		return "due"
	case left < time.Minute:
		return "<1m"
	case left < time.Hour:
		return fmt.Sprintf("%dm", left/time.Minute)
	default:
		return fmt.Sprintf("%dH%dm", left/time.Hour, left/time.Minute%60)
	}
}

func status(p manager.Profile, now time.Time) string {
	if p.Provider == agyID && p.Enabled && p.Status == "saved" && p.Health == "pending" {
		return "saved"
	}
	return ui.HealthLabel(p, now)
}

// Sanitize untrusted inputs before adding any of the dashboard's own styles.
func clean(text string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return '?'
		}
		return r
	}, text)
}

func clipped(text string, width int) string {
	if width <= 0 {
		return ""
	}
	safe := clean(text)
	if len(safe) > width {
		return safe[:width-1] + "~"
	}
	return safe
}

func middle(text string, width int) string {
	safe := clean(text)
	if len(safe) <= width {
		return safe
	}
	if width < 3 {
		return clipped(safe, width)
	}
	left := (width - 1) / 2
	return safe[:left] + "~" + safe[len(safe)-(width-left-1):]
}

func (d *dashboard) paint(text, code string) string {
	if !d.color || text == "" || code == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// Apply after padding plain-text measurements. Reset only the text color
// to preserve the surrounding row's inverse selection or disabled dimming.
func (d *dashboard) paintUnits(text string, inverse bool) string {
	if !d.color {
		return text
	}
	accent, restore := "\x1b[36m", "\x1b[39m"
	if inverse {
		// In reverse video the background color controls the glyphs.
		accent, restore = "\x1b[44m", "\x1b[49m"
	}
	var out strings.Builder
	start := 0
	for i := 1; i < len(text); i++ {
		if text[i-1] < '0' || text[i-1] > '9' || !strings.ContainsRune("%Hmhds", rune(text[i])) {
			continue
		}
		out.WriteString(text[start:i])
		out.WriteString(accent)
		out.WriteByte(text[i])
		out.WriteString(restore)
		start = i + 1
	}
	if start == 0 {
		return text
	}
	out.WriteString(text[start:])
	return out.String()
}

// Add whole optional fields, never half a service state or a shortcut.
func fit(width int, fields ...string) string {
	var text string
	for _, field := range fields {
		field = clean(field)
		if field == "" {
			continue
		}
		candidate := field
		if text != "" {
			candidate = text + "  |  " + field
		}
		if len(candidate) <= width {
			text = candidate
		}
	}
	return text
}

func (d *dashboard) capacity() int {
	room := d.height - 6
	if d.height >= detailsHeight && !d.hideDetails {
		room -= 6
	}
	return max(1, room)
}

func (d *dashboard) view(cols, rows int, now time.Time) string {
	width := max(1, cols-1)
	if r := d.panel.refill; r != nil && (cols != d.cols || rows != d.height) {
		r.use, r.layout = false, refillLayout{}
	}
	d.cols, d.height = cols, rows
	d.frameTime, d.dialogLayout = now, dialogLayout{}
	if cols < minCols || rows < minRows {
		return clipped("Resize to 51x8 or larger. q quits.", width)
	}
	switch {
	case d.editor != nil:
		return d.policyView(width, rows)
	case d.login != nil:
		return d.loginView()
	case d.panel.kind != 0 && len(menus[d.panel.kind]) == 0:
		return d.panelView(width, now)
	case d.filterDraft != nil:
		return d.prompt("Filter profiles", "Text to match", *d.filterDraft)
	}

	return d.baseView(width, rows, now)
}

func (d *dashboard) baseView(width, rows int, now time.Time) string {
	d.ensureVisibleSort()
	top := d.firstRow()
	end := min(len(d.rows), top+d.capacity())
	lines := make([]string, 0, rows)
	lines = append(lines, d.menuBar(width))
	row, _ := d.selected()
	agy := row.Provider == agyID
	preview, policy, nextID := d.selectedSwitch()
	active := preview.Active
	if active == "" {
		active = "-"
	}
	mode, strategy := "-", "-"
	if policy != nil {
		mode, strategy = policy.Mode, strategyLabel(policy.Strategy)
	}
	monitor := ""
	if d.monitor != "" {
		monitor = "Monitor " + d.monitorLabel()
	}
	// Reserve six characters for a long active name before fitting optional fields.
	prefix := "Active "
	for _, p := range d.catalog() {
		if p.Provider == agyID {
			prefix = "Codex active "
			break
		}
	}
	if agy {
		prefix = "AGY active "
	}
	room := width - len(prefix) - len("  |  ")
	relay := ""
	switch d.relay.Status {
	case "running":
		relay = "Relay on"
	case "unknown", "stopping":
		relay = "Relay " + d.relay.Status
	}
	if d.relay.Proxy {
		relay = "Proxy " + d.relay.Status
	}
	if agy {
		relay = ""
	}
	modeLabel := "Mode " + mode
	if policy != nil && policy.QuotaPaused {
		modeLabel += ", quota rules paused"
		// Keep both relay routing and paused quota rules visible at 51x8.
		if relay != "" && len(relay+"  |  "+modeLabel) > room-6 {
			modeLabel = relay + " | " + mode + ", quota paused"
			relay = ""
			if len(modeLabel) > room-6 {
				prefix = "* "
				room = width - len(prefix) - len("  |  ")
			}
		}
	}
	if agy {
		modeLabel = agyFamilyLabel(d.agyFamily()) + "  " + mode
		if policy != nil && policy.QuotaPaused {
			modeLabel += ", paused"
		}
	}
	state := fit(room-6, relay, modeLabel, monitor, "Strategy "+strategy)
	lines = append(lines, fit(width, prefix+middle(active, min(32, room-len(state))), state))
	if len(d.rows) == 0 && d.query == "" {
		return d.emptyView(lines, width, rows, now)
	}
	count := "0 profiles"
	if end > 0 {
		count = fmt.Sprintf("Profiles %d-%d/%d", top+1, end, len(d.rows))
	}
	search := "Ctrl+F filter"
	left := ""
	if width < 63 {
		left = "Quota left"
	}
	if d.query != "" {
		search = "Filter " + middle(d.query, min(12, width-len(count)-22)) + "  ^G clear"
	}
	lines = append(lines, d.paint(fit(width, count, search, left, "Sort "+orders[d.order]+" "+d.arrow(), "S sort  - reverse"), "36"))
	layout := tableLayout(width, d.extra)
	lines = append(lines, d.paint(layout.header(orders[d.order], d.arrow()), "1"))
	visibleNext := false
	for i := top; i < end; i++ {
		p := d.rows[i]
		isNext := p.ID != "" && (p.ID == d.candidateID || p.ID == d.agyNext) && d.role(p) == roleStandby
		visibleNext = visibleNext || isNext && p.ID == nextID
		lines = append(lines, d.tableRow(layout, p, i == d.cursor, isNext, now))
	}
	if len(d.rows) == 0 {
		lines = append(lines, "No matches. Ctrl+G clears the filter.")
	}
	for len(lines) < 4+d.capacity() {
		lines = append(lines, "")
	}
	if len(d.rows) > 0 && rows >= detailsHeight && !d.hideDetails {
		title := fmt.Sprintf("%s  %d/3   Left/Right page   . hide ", pages[d.page], d.page+1)
		lines = append(lines, d.paint(title+strings.Repeat("-", width-len(title)), "1;36"))
		if p, ok := d.selected(); ok {
			label := status(p, now)
			name := p.Name
			if p.Provider == agyID {
				name = "AGY / " + name
			}
			name = middle(name, width-detailLabelWidth-len(label)-len("  |  "))
			lines = append(lines, d.paint(detailRow("Profile", name+"  |  "+label), "1"))
			for i, line := range d.detailLines(p, now, d.page, width) {
				lines = append(lines, d.detailLine(i, line))
			}
		} else {
			lines = append(lines, "Use Up or Down to select a profile.")
		}
	}
	for len(lines) < rows-2 {
		lines = append(lines, "")
	}
	hint := fit(width, "Enter activate", "R next", "U refresh", "! checks", ". details", "N sign in")
	if width < 63 {
		hint = "Enter use   R next   U refresh   ! checks"
	}
	p, selected := d.selected()
	if selected && p.Provider == agyID {
		hint = "Enter use   R next   U usage   V pools   # models"
	}
	if !selected {
		hint = "Up/Down select"
		if d.query != "" {
			hint += "    Ctrl+G clear filter"
		}
		if len(d.rows) == 0 {
			hint = "Ctrl+F edit filter    Ctrl+G clear filter"
		}
	}
	if !visibleNext && nextID != "" {
		target := "R switch to " + middle(preview.Candidate, min(26, width-26))
		if selected {
			hint = fit(width, target, "U refresh", "Enter activate", "! checks")
		} else if d.query != "" {
			hint = fit(width, target, "Ctrl+G clear", "Up/Down select")
		} else {
			hint = fit(width, target, hint)
		}
	}
	lines = append(lines, d.paint(hint, "36"))
	lines = append(lines, d.footer(width, now, fit(width, "> cursor", "* active", "? preview", "J re-login", "L rename")))
	return d.dashboardFrame(lines, width)
}

func (d *dashboard) detailLine(row int, line string) string {
	if len(line) <= detailLabelWidth {
		return line
	}
	label, value := line[:detailLabelWidth], line[detailLabelWidth:]
	if d.page == 0 || d.page == 1 && row == 0 {
		value = d.paintUnits(value, false)
	}
	return d.paint(label, "1") + value
}

func (d *dashboard) emptyView(lines []string, width, rows int, now time.Time) string {
	if rows >= 10 {
		lines = append(lines, "")
	}
	lines = append(lines, d.paint("No profiles. I import login   N sign in", "1"))
	if rows >= 10 {
		lines = append(lines, "")
	}
	lines = append(lines, "Press N to choose Codex or Antigravity.", "Then name the profile and sign in.", "Press I to import an existing login.")
	for len(lines) < rows-2 {
		lines = append(lines, "")
	}
	lines = append(lines, d.paint("I import   N sign in   F1 help", "36"), d.footer(width, now, ""))
	return d.dashboardFrame(lines, width)
}

func (d *dashboard) footer(width int, now time.Time, fallback string) string {
	message := d.message
	if d.busy && !d.started.IsZero() {
		timer := fmt.Sprintf("  %ds", max(0, int(now.Sub(d.started).Seconds())))
		message = clipped(message, width-len(timer)) + timer
	} else if message == "" {
		message = fallback
	}
	return clipped(message, width)
}
