package tui

import (
	"fmt"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
)

func healthColor(p manager.Profile, label string) string {
	switch {
	case !p.Enabled:
		return "2"
	case p.Status != "saved":
		return "1;31"
	case p.Health == "ready":
		return "32"
	case p.Health == "pending" || p.Health == "unsupported":
		return ""
	case label == "cooldown" || label == "depleted",
		p.Health == "depleted" || p.Health == "stale" || p.Health == "cooldown" || p.Health == "refresh_needed":
		return "1;33"
	default:
		return "1;31"
	}
}

func (d *dashboard) tableRow(l layout, p manager.Profile, selected, next bool, now time.Time) string {
	cursor, active := " ", " "
	if selected {
		cursor = ">"
	}
	if p.Active {
		active = "*"
	} else if !p.Enabled {
		active = "!"
	}
	label := status(p, now)
	if len(label) > l.health {
		label = map[string]string{
			"Google verification required": "verify",
			"AGY CLI unavailable":          "CLI error",
			"service unavailable":          "upstream",
			"access denied":                "denied",
			"model error":                  "model",
			"request rejected":             "rejected",
			"request timed out":            "timeout",
			"model at capacity":            "capacity",
			"re-login required":            "re-login", "sign-in required": "re-login", "refresh needed": "refresh",
			"rate limited": "limited", "network error": "offline", "route error": "route",
			"login changed": "changed", "invalid response": "bad reply", "unsupported": "no usage",
			"unavailable": "upstream", "check failed": "failed", "storage error": "file error",
		}[label]
		if label == "" {
			label = "error"
		}
	}
	style := ""
	if selected {
		style = "7"
	} else if !p.Enabled {
		style = "2"
	}
	cell := func(s, code string) string {
		if code == "" {
			code = style
		} else if selected {
			code += ";7"
		}
		return d.paint(s, code)
	}
	suffix := ""
	if next {
		suffix = nextTag
	}
	// Reserve one terminal cell for the priority star. Keep the selection,
	// active/disabled marker and [Next] visible even on narrow terminals.
	prefix := cell(cursor+active, "")
	room := l.name - len(suffix)
	if p.Priority {
		prefix += cell("★", "1;33")
		room--
	}
	name := middle(p.Name, room)
	if p.Provider == agyID {
		name = "AGY " + middle(p.Name, room-4)
	}
	line := prefix + cell(" "+name, "") + cell(suffix, "1;36")
	role := d.role(p)
	roleText := role.String()
	if p.Provider == agyID && p.Enabled && !p.Active && p.Status == "saved" && p.Live == nil {
		roleText = "Manual"
	}
	if role == roleDisabled {
		roleText = "-"
	}
	line += cell(strings.Repeat(" ", room-len(name))+l.gap+centered(roleText, roleWidth)+l.gap, "")
	// Keep the health color confined to the label, including on the inverse row.
	left := (l.health - len(label)) / 2
	line += cell(strings.Repeat(" ", left), "") + cell(label, healthColor(p, label))
	line += cell(strings.Repeat(" ", l.health-len(label)-left)+l.gap, "")
	cached := cachedQuota(p)
	short, week := window(p, "short"), window(p, "weekly")
	var usage string
	if cached && (short.RemainingPercent != nil || week.RemainingPercent != nil) {
		usage = centered("Cached", usageWidth)
	} else {
		// Align the joining brackets, including when just one window is known.
		usage = windowPair(percent(short.RemainingPercent), percent(week.RemainingPercent), usageWidth/2, usageWidth)
	}
	line += cell(d.paintUnits(usage, selected), "")
	for _, col := range optional[:l.extra] {
		value := "-"
		switch col.key {
		case "checked":
			if p.Enabled && p.Live != nil && !p.Live.CheckedAt.IsZero() && !p.Live.CheckedAt.After(now) {
				value = interval(now.Sub(p.Live.CheckedAt))
			}
		case "5h reset":
			left, right := "-", "-"
			if !cached {
				left, right = resetCountdown(short.ResetAt, now), resetCountdown(week.ResetAt, now)
				if p.NeedsWeeklyStart(now) {
					right = "start"
				}
			}
			value = windowPair(left, right, shortResetWidth, col.size)
		case "refills":
			if !cached && p.Quota != nil && p.Quota.ResetCredits != nil {
				value = fmt.Sprint(*p.Quota.ResetCredits)
			}
		case "plan":
			if p.Quota != nil {
				value = quotaIdentifier(p.Quota.Plan)
			}
		}
		value = centered(value, col.size)
		if col.key == "checked" || col.key == "5h reset" {
			value = d.paintUnits(value, selected)
		}
		line += cell(extraGap+value, "")
	}
	return line
}

func windowPair(short, week string, split, width int) string {
	left := "[" + clipped(short, split-2) + "]"
	right := "[" + clipped(week, width-split-2) + "]"
	return fmt.Sprintf("%*s%-*s", split, left, width-split, right)
}
