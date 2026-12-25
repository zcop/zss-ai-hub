package tui

import (
	"fmt"
	"strings"
)

type shortcut struct{ key, action string }

type helpSection struct {
	title string
	rows  []shortcut
}

// Keep help aligned with the selected provider's quota and switching menus.
var agyShortcuts = map[string]shortcut{
	"Ctrl+R":    {"#", "List available models"},
	"F3 then P": {"F then Tab", "Edit named quota pools"},
	"1":         {"F then F", "Set failed check limit"},
	"O":         {"F then A", "Switch on login / verify"},
	"Z":         {"F then G", "Cycle route fallback"},
	"6":         {"F", "Edit family thresholds"},
}

// Wide terminals show adjacent sections side by side. At the minimum width
// every key and its description still fit together on one line.
var helpSections = []helpSection{
	{"Navigation", []shortcut{
		{"Up / k", "Move selection up"},
		{"Down / j", "Move selection down"},
		{"PgUp/PgDn", "Move one page"},
		{"Home/End", "First or last profile"},
		{"Ctrl+F", "Filter profiles"},
		{"Ctrl+G/Esc", "Clear filter"},
		{"Tab", "Open or advance menu"},
		{"Shift+Tab", "Previous menu"},
		{"Ctrl+D", "Minimize to shell"},
		{"Q", "Show exit options"},
	}},
	{"Accounts  [F2]", []shortcut{
		{"N", "Sign in by provider"},
		{"Shift+J", "Re-login"},
		{"I", "Import existing login"},
		{"L", "Rename profile"},
		{"Enter / A", "Activate profile"},
		{"R", "Switch to [Next]"},
		{"E", "Enable or disable"},
		{"M", "Start a one-hour hold"},
		{"C", "Clear holds and failures"},
		{"D", "Remove profile"},
	}},
	{"Display", []shortcut{
		{"S", "Cycle sort column"},
		{"-", "Reverse sort"},
		{"+", "Toggle extra columns"},
		{". / Ctrl+T", "Toggle details"},
		{"Left/Right", "Change detail page"},
		{"Ctrl+E", "Show selected email"},
		{"T", "Change redraw interval"},
	}},
	{"Quota  [F3]", []shortcut{
		{"V", "View cached quota pools"},
		{"U", "Refresh (may switch)"},
		{"Shift+K", "Check without switching"},
		{"Ctrl+R", "Use reset credit"},
		{"F3 then P", "Start weekly windows"},
		{"Ctrl+P", "Set usage check interval"},
		{"!", "View check details"},
		{"?", "Preview next switch"},
	}},
	{"Switching and quota  [F4]", []shortcut{
		{"F", "Edit quota and strategy"},
		{"W", "Toggle auto/manual mode"},
		{"B", "Pause or resume rules"},
		{"1", "Review failover presets"},
		{"O", "Cycle daemon policy"},
		{"Z", "Error failover & routing"},
		{"Ctrl+L", "View switch history"},
		{"Ctrl+O", "Clear manager hold only"},
	}},
	{"Relay and monitor  [F6]", []shortcut{
		{"2", "Show service status"},
		{"8", "Toggle automatic startup"},
		{"7", "Start both and minimize"},
		{"9", "Start HTTPS relay"},
		{"0", "Stop HTTPS relay"},
		{"X", "Move or start monitor"},
		{"Ctrl+B", "Start background monitor"},
		{"Ctrl+W", "Start with log watch"},
		{"Ctrl+X", "Stop monitor"},
		{"/", "Show launch options"},
	}},
	{"Settings  [F5]", []shortcut{
		{"G", "Features and startup"},
		{"H", "View paths and storage"},
		{"6", "Capture live token"},
		{"3", "Restart Codex daemon"},
		{"Y", "Acknowledge restart"},
		{"4", "Toggle legacy HTTP proxy"},
		{"5", "Link or unlink config"},
		{"P", "Manage proxy routes"},
	}},
	{"Reading the table", []shortcut{
		{">", "Selected row"},
		{"*", "Active login"},
		{"★", "Priority (F2 then P)"},
		{"Standby", "Eligible to switch in"},
		{"Out", "Outside rotation"},
		{"Usage", "Quota left [5h][weekly]"},
		{"Reset", "Time left [5h][weekly]"},
		{"[Next]", "Next standby for R"},
	}},
}

const (
	helpKeyWidth = 12
	helpDivider  = " | "
)

type helpRow struct {
	section, index int
}

// Measure the longest shortcut so a long left-hand action can never
// push a key or description in the second column out of the dialog.
func helpColumnWidth() int {
	width := 0
	for _, section := range helpSections {
		width = max(width, len(section.title))
		for _, row := range section.rows {
			width = max(width, helpKeyWidth+len(row.action))
		}
	}
	return width
}

func helpRows(columns int) []helpRow {
	var rows []helpRow
	for i := 0; i < len(helpSections); i += columns {
		n := len(helpSections[i].rows)
		if columns == 2 && i+1 < len(helpSections) {
			n = max(n, len(helpSections[i+1].rows))
		}
		for j := range n {
			rows = append(rows, helpRow{i, j})
		}
	}
	return rows
}

func (d *dashboard) helpLine(r helpRow, heading bool, columns, width int) string {
	var line strings.Builder
	selected, _ := d.selected()
	for i := range columns {
		if i > 0 {
			line.WriteString(d.paint(helpDivider, "2;36"))
		}
		if r.section+i >= len(helpSections) {
			break
		}
		section := helpSections[r.section+i]
		switch {
		case r.index >= len(section.rows):
			line.WriteString(strings.Repeat(" ", width))
		case heading:
			line.WriteString(d.paint(fmt.Sprintf("%-*s", width, strings.ToUpper(section.title)), "1;36"))
		default:
			entry := section.rows[r.index]
			if selected.Provider == agyID {
				if replacement, ok := agyShortcuts[entry.key]; ok {
					entry = replacement
				}
			}
			line.WriteString(d.paint(fmt.Sprintf("%-*s", helpKeyWidth, entry.key), "1"))
			line.WriteString(fmt.Sprintf("%-*s", width-helpKeyWidth, entry.action))
		}
	}
	return line.String()
}

// Keep each heading with its first visible shortcut, including when the user
// scrolls into the middle of a section. Use spare lines for section gaps.
func helpPage(rows []helpRow, start, step, room int) (count, gaps int) {
	room-- // heading for the first visible section
	for i := start; i >= 0 && i < len(rows); i += step {
		if i != start && rows[i].section != rows[i-step].section {
			if room < 2 {
				break
			}
			room--
		}
		if room == 0 {
			break
		}
		room--
		count++
	}
	return count, room
}

func (d *dashboard) helpView() string {
	span := min(95, d.cols-1)
	columns := 1
	if span-4 >= 2*helpColumnWidth()+len(helpDivider) {
		columns = 2
	}
	width := (span - 4 - (columns-1)*len(helpDivider)) / columns
	rows := helpRows(columns)
	room := d.height - 4
	lastPage, _ := helpPage(rows, len(rows)-1, -1, room)
	start := min(max(0, d.panel.scroll), len(rows)-lastPage)
	d.panel.scroll = start
	page, gaps := helpPage(rows, start, 1, room)
	var lines []string
	for i, r := range rows[start : start+page] {
		if i == 0 || r.index == 0 {
			if i > 0 && gaps > 0 {
				lines = append(lines, "")
				gaps--
			}
			lines = append(lines, d.helpLine(r, true, columns, width))
		}
		lines = append(lines, d.helpLine(r, false, columns, width))
	}
	position := fmt.Sprintf("Rows %d-%d of %d", start+1, start+page, len(rows))
	buttons, hits := d.dialogButtons(span, (d.height-len(lines)-4)/2+len(lines)+1, []string{"Close"}, 0)
	lines = append(lines, d.paint(position, "36")+buttons[len(position):])
	frame := d.modal(titles[keyF1], lines, span, "Up/Down scroll   PgUp/PgDn page   Esc close")
	d.dialogLayout.page = page
	d.dialogLayout.pageUp, _ = helpPage(rows, start-1, -1, room)
	d.dialogLayout.buttons = hits
	return frame
}
