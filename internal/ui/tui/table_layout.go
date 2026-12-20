package tui

import (
	"fmt"
	"strings"
)

type layout struct {
	name, health, extra int
	gap                 string
}

const (
	profileWidth    = 24
	roleWidth       = len("Standby")
	usageWidth      = len("[100%][100%]")
	shortResetWidth = len("[5H59m]")
	resetWidth      = shortResetWidth + len("[167H59m]")
	nextTag         = " [Next]"
	extraGap        = "   "
)

type tableColumn struct {
	key, weekKey, title string
	size                int
}

var optional = [...]tableColumn{
	{"checked", "", "CHECKED", 7}, {"5h reset", "week reset", "RESET", resetWidth},
	{"refills", "", "REFILLS", 7}, {"plan", "", "PLAN", 10},
}

func tableLayout(width int, extra bool) layout {
	l := layout{health: 16}
	if width < 63 {
		l.health = 10
	}
	l.name = width - 3 - (roleWidth + 1) - (l.health + 1) - (usageWidth + 1)
	// Wide terminals start expanded. On request, smaller ones trade
	// some name space for optional columns while preserving the suffix.
	wide := width >= 90
	if wide != extra {
		keep := 14 + len(nextTag)
		if !wide {
			keep = 14
		}
		for _, field := range optional {
			space := field.size + len(extraGap)
			// At 80 columns, + can show both timers with compact health labels.
			if field.weekKey != "" && l.name-space < keep && l.name-space+l.health-10 >= keep {
				l.name += l.health - 10
				l.health = 10
			}
			if l.name-space < keep {
				break
			}
			l.name -= space
			l.extra++
		}
	}
	// Stop growing Profile once a name and the next marker fit comfortably.
	// Spare space can separate the first four columns by up to three cells.
	l.gap = extraGap[:1+min(2, max(0, l.name-profileWidth)/3)]
	l.name = min(profileWidth, l.name)
	return l
}

func (d *dashboard) arrow() string {
	numeric := orders[d.order] == "short" || orders[d.order] == "weekly" || orders[d.order] == "refills"
	if numeric != d.reverse {
		return "v"
	}
	return "^"
}

func centered(text string, width int) string {
	text = clipped(text, width)
	left := (width - len(text)) / 2
	return strings.Repeat(" ", left) + text + strings.Repeat(" ", width-len(text)-left)
}

// Include a leading cell for the sort arrow so sorting never shifts a column.
func (c tableColumn) heading(order, arrow string) string {
	if c.weekKey != "" {
		short, week := "5H", "WK"
		switch order {
		case c.key:
			short = arrow + short
		case c.weekKey:
			week = arrow + week
		}
		return " " + centered(c.title+" "+short+"/"+week, c.size)
	}
	title := centered(c.title, c.size)
	if c.key == "name" {
		title = fmt.Sprintf("%-*s", c.size, c.title)
	}
	if order != c.key {
		return " " + title
	}
	start := strings.Index(title, c.title)
	return title[:start] + arrow + title[start:]
}

// Headings and mouse hit boxes share the same padding and sort markers.
func (l layout) headings(visit func(tableColumn, string)) {
	visit(tableColumn{key: "name", title: "PROFILE", size: l.name}, "  ")
	visit(tableColumn{key: "role", title: "ROLE", size: roleWidth}, l.gap[:len(l.gap)-1])
	visit(tableColumn{key: "health", title: "HEALTH", size: l.health}, l.gap[:len(l.gap)-1])
	visit(tableColumn{"short", "weekly", "USAGE", usageWidth}, l.gap[:len(l.gap)-1])
	for _, col := range optional[:l.extra] {
		visit(col, extraGap[:len(extraGap)-1])
	}
}

func (l layout) header(order, arrow string) string {
	var line strings.Builder
	l.headings(func(c tableColumn, padding string) {
		line.WriteString(padding)
		line.WriteString(c.heading(order, arrow))
	})
	return line.String()
}

func (l layout) columnAt(x int, order string) string {
	var key string
	l.headings(func(c tableColumn, padding string) {
		x -= len(padding)
		if x >= 0 && x <= c.size {
			key = c.key
			if c.weekKey != "" && x > strings.IndexByte(c.heading(order, "^"), '/') {
				key = c.weekKey
			}
		}
		x -= 1 + c.size
	})
	return key
}
