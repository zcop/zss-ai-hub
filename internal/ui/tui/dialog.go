package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Strip trusted SGR spans before dimming the background.
func dimLines(lines []string, color bool) {
	for i, line := range lines {
		line = sgrStyle.ReplaceAllString(line, "")
		if color && line != "" {
			line = "\x1b[2m" + line + "\x1b[0m"
		}
		lines[i] = line
	}
}

func (d *dashboard) overlay(lines []string, y, left, span int, content string) {
	// User text is sanitized to ASCII. Trusted markers such as ★ also
	// occupy one column, but may take several bytes to encode.
	behind := []rune(sgrStyle.ReplaceAllString(lines[y], ""))
	before := fmt.Sprintf("%-*s", left, string(behind[:min(len(behind), left)]))
	after := string(behind[min(len(behind), left+span):])
	lines[y] = d.paint(before, "2") + content + d.paint(after, "2")
}

func padRule(text string, width int) string {
	text = clipped(text, width)
	return text + strings.Repeat("-", width-len(text))
}

type dialogLayout struct {
	top, left, span, page int
	pageUp                int // optional size when headings change the previous page length
	buttons               []buttonHit
}
type buttonHit struct{ x, y, width int }

func (d *dashboard) dialogHit(event mouseEvent) int {
	l := d.dialogLayout
	if event.button != 0 || l.span == 0 {
		return -1
	}
	closeX := l.left + l.span - 6
	if event.y == l.top && event.x >= closeX && event.x < closeX+3 {
		return -2
	}
	for i, b := range l.buttons {
		if event.y == b.y && event.x >= b.x && event.x < b.x+b.width {
			return i
		}
	}
	return -1
}

// Custom editors supply styled rows, already padded to span-4 cells.
func (d *dashboard) modal(title string, lines []string, span int, hint string) string {
	span = min(d.cols-1, span)
	lines = lines[:min(len(lines), d.height-3)]
	left, top := (d.cols-span)/2, (d.height-len(lines)-3)/2
	d.dialogLayout = dialogLayout{top: top, left: left, span: span}
	var background []string
	if d.panel.kind == keyF1 {
		// Keep clipped table labels and shortcuts out of the help margins.
		background = make([]string, d.height)
	} else {
		background = strings.Split(d.baseView(d.cols-1, d.height, d.frameTime), "\r\n")
		dimLines(background, d.color)
	}
	background[d.height-2] = ""
	background[d.height-1] = d.paint(clipped(hint, d.cols-1), "36")
	border := func(s string) string { return d.paint(s, "1;36") }
	heading := " " + middle(title, span-9) + " "
	d.overlay(background, top, left, span, border("+"+padRule(heading, span-7)+"[x]--+"))
	for i, line := range lines {
		n := utf8.RuneCountInString(sgrStyle.ReplaceAllString(line, ""))
		if n > span-4 {
			line = clipped(sgrStyle.ReplaceAllString(line, ""), span-4)
		}
		d.overlay(background, top+i+1, left, span, border("| ")+line+strings.Repeat(" ", max(0, span-4-n))+border(" |"))
	}
	d.overlay(background, top+len(lines)+1, left, span, border("+"+strings.Repeat("-", span-2)+"+"))
	return strings.Join(background, "\r\n")
}

func (d *dashboard) prompt(title, label, value string) string {
	span := min(64, d.cols-1)
	body := wrapped(strings.Split(label, "\n"), span-4)
	if len(body) > d.height-4 {
		body = body[len(body)-(d.height-4):]
	}
	value = clean(value)
	body = append(body, d.paint(value[max(0, len(value)-(span-5)):]+"_", "1;32"))
	return d.modal(title, body, span, "Enter confirm   Esc cancel")
}

func (d *dashboard) dialog(title string, body, buttons []string, focus int, hint string) string {
	span := min(d.cols-1, 76)
	width := span - 4
	body = wrapped(body, width)
	page := min(max(2, len(body)), d.height-5)
	start := min(max(0, d.panel.scroll), max(0, len(body)-page))
	d.panel.scroll = start
	lines := make([]string, page)
	copy(lines, body[start:])
	// Style after wrapping so escape codes do not count as display cells.
	for i, line := range lines {
		switch d.panel.kind {
		case panelDetails:
			lines[i] = d.detailLine(start+i, line)
		case panelChecks:
			if len(line) > checkLabelWidth {
				lines[i] = d.paint(line[:checkLabelWidth], "1") + d.paintUnits(line[checkLabelWidth:], false)
			}
		case panelQuota:
			if start+i != 1 { // The second line can contain a plan identifier.
				lines[i] = d.paintUnits(line, false)
			}
		}
	}
	label := ""
	if page < len(body) {
		label = fmt.Sprintf(" Up/Down %d-%d/%d ", start+1, start+page, len(body))
		if len(hint)+19 < d.cols {
			hint = "PgUp/PgDn scroll   " + hint
		}
	}
	lines = append(lines, d.paint(padRule(label, width), "1;36"))
	row, hits := d.dialogButtons(span, (d.height-page-5)/2+page+2, buttons, focus)
	lines = append(lines, row)
	frame := d.modal(title, lines, span, hint)
	d.dialogLayout.buttons = hits
	d.dialogLayout.page = page
	return frame
}

func (d *dashboard) dialogButtons(span int, y int, buttons []string, focus int) (string, []buttonHit) {
	x := span - 4
	hits := make([]buttonHit, len(buttons))
	row := ""
	for i := len(buttons) - 1; i >= 0; i-- {
		text := "[ " + buttons[i] + " ]"
		if i == focus && !d.color {
			text = "[>" + buttons[i] + "<]"
		}
		if i != len(buttons)-1 {
			row = " " + row
			x--
		}
		x -= len(text)
		hits[i] = buttonHit{x: x + (d.cols-span)/2 + 2, y: y, width: len(text)}
		if i == focus {
			text = d.paint(text, "1;7")
		}
		row = text + row
	}
	return strings.Repeat(" ", max(0, x)) + row, hits
}

func (d *dashboard) scrollDialog(key byte) bool {
	page := max(1, d.dialogLayout.page)
	switch key {
	case keyUp, 'k':
		d.panel.scroll--
	case keyDown, 'j':
		d.panel.scroll++
	case keyPageUp:
		if d.dialogLayout.pageUp > 0 {
			page = d.dialogLayout.pageUp
		}
		d.panel.scroll -= page
	case keyPageDown:
		d.panel.scroll += page
	case keyHome:
		d.panel.scroll = 0
	case keyEnd:
		d.panel.scroll = 1 << 30
	default:
		return false
	}
	d.panel.scroll = max(0, d.panel.scroll)
	return true
}
