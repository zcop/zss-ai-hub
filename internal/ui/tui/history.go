package tui

import (
	"context"
	"fmt"
	"strings"

	"zss.local/zai/internal/manager"
)

type historyResult struct {
	events []manager.SwitchEvent
}

func (d *dashboard) showHistory() operation {
	// Only the worker writes the result. The terminal loop reads it after
	// receiving completion and discards it if the user has left the panel.
	result := &historyResult{}
	d.historyRequest, d.busy = result, true
	d.panel = panel{kind: panelHistory, text: "Reading switch history..."}
	return func(ctx context.Context, m *manager.Manager) string {
		events, err := m.SwitchHistory(ctx)
		if err != nil {
			return "Could not read switch history."
		}
		if len(events) == 0 {
			return "No switches recorded yet."
		}
		result.events = events
		return ""
	}
}

func historyName(name string) string {
	if name == "" {
		return "-"
	}
	for i := range len(name) {
		if !nameCharacter(name[i], i) {
			return "?"
		}
	}
	return name
}

// Never print arbitrary catalog text as a switch reason.
func historyReason(reason string) string {
	if reason == "relay_stopped" {
		return "relay stopped"
	}
	code, relay := strings.CutPrefix(reason, "relay_")
	label := map[string]string{
		"resumed": "resumed", "manual": "manual", "next": "next", "launch": "launch", "disabled": "disabled",
		"worker_quota":          "quota rejected",
		"verification_required": "Google verification",
		"quota":                 "quota", "quota_retry": "quota retry", "pool_quota": "pool quota", "auth_required": "sign-in",
		"refresh_failures": "check failures",
		"route_codex":      "Codex route", "route_review": "Review route",
		"route_gemini": "Gemini route", "route_other": "Claude/GPT route",
		"next_gemini": "next Gemini", "next_other": "next Claude/GPT",
		"external_quota": "quota report", "external_auth": "sign-in report",
	}[code]
	if label == "" {
		return "unknown"
	}
	if relay {
		return "relay " + label
	}
	return label
}

func (p panel) historyLines(width int) []string {
	if p.text != "" {
		return []string{p.text}
	}
	layout := "2006-01-02 15:04"
	if width >= 70 {
		layout += ":05"
	}
	lines := make([]string, 0, len(p.history))
	for _, e := range p.history {
		stamp := e.At.UTC().Format(layout)
		reason := historyReason(e.Reason)
		from, to := e.NamesAtSwitch()
		from, to = historyName(from), historyName(to)
		// Keep the date and reason intact. A short name lends its unused
		// space to the other name, preserving both ends of long names.
		room := min(128, width-len(stamp)-len(reason)-len("   ->   "))
		left := min(len(from), max(room/2, room-len(to)))
		change := middle(from, left) + " -> " + middle(to, room-left)
		lines = append(lines, fmt.Sprintf("%s  %-*s  %s", stamp, room+4, change, reason))
	}
	return lines
}
