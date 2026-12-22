package tui

import (
	"fmt"
	"strconv"
	"strings"

	"zss.local/zai/internal/manager"
)

// Keep all three answers local until the last routing prompt is accepted.
func (d *dashboard) routingKey(key byte) operation {
	e := d.editor
	if key == 27 {
		d.editor, d.message = nil, "Routing changes canceled."
		return nil
	}
	if e.field == 'G' && (key == '\t' || key == keyRight) {
		e.draft.FamilyFallback = e.entry
		e.advancedKey('G')
		e.entry, e.hint = e.draft.FamilyFallback, ""
		return nil
	}
	field := e.field
	e.edit(key)
	if e.field != 0 {
		return nil
	}
	switch field {
	case 'R':
		e.advancedKey('F')
	case 'F':
		e.field, e.entry = 'G', e.draft.FamilyFallback
	case 'G':
		return d.savePolicy()
	}
	return nil
}

func (e *policyEditor) advancedKey(key byte) {
	switch key {
	case 'a', 'A':
		e.draft.InvalidAuth = !e.draft.InvalidAuth
	case 'k', 'K':
		if e.draft.ProxyFallback == manager.ProxyFallbackDirect {
			e.draft.ProxyFallback = manager.ProxyFallbackKill
		} else {
			e.draft.ProxyFallback = manager.ProxyFallbackDirect
		}
	case 'f', 'F':
		e.field, e.entry = 'F', strconv.Itoa(e.draft.FailureThreshold)
	case 'g', 'G':
		switch e.draft.FamilyFallback {
		case "same-family-first":
			e.draft.FamilyFallback = "same-account-first"
		case "same-account-first":
			e.draft.FamilyFallback = "strict-family"
		default:
			e.draft.FamilyFallback = "same-family-first"
		}
	case 'l', 'L':
		e.field, e.entry = 'L', e.draft.Pools
	case 'm', 'M':
		if e.draft.Match == "all" {
			e.draft.Match = "any"
		} else {
			e.draft.Match = "all"
		}
	case 'o', 'O':
		switch e.draft.DaemonPolicy {
		case manager.DaemonGraceful:
			e.draft.DaemonPolicy = manager.DaemonRestart
		case manager.DaemonRestart:
			e.draft.DaemonPolicy = manager.DaemonIgnore
		default:
			e.draft.DaemonPolicy = manager.DaemonGraceful
		}
	case 'r', 'R':
		e.field, e.entry = 'R', strconv.FormatFloat(e.draft.AlternateThreshold, 'f', -1, 64)
	case 't', 'T':
		e.field, e.entry = 'T', strconv.Itoa(e.draft.MaxAgeSeconds)
	case '+', '=', '-':
		adjustThreshold(&e.draft.PoolThreshold, key)
	}
}

func (e *policyEditor) edit(key byte) {
	switch key {
	case 27:
	case 21: // Ctrl+U
		e.entry, e.hint = "", ""
		return
	case 8, 127:
		if len(e.entry) > 0 {
			e.entry = e.entry[:len(e.entry)-1]
		}
		e.hint = ""
		return
	case '\r', '\n':
		n, err := strconv.Atoi(e.entry)
		switch e.field {
		case 'F':
			if err != nil || n < 0 {
				e.hint = "Enter zero to disable or a positive count."
				return
			}
			e.draft.FailureThreshold = n
		case 'G':
			if !manager.ValidFamilyFallback(e.entry) {
				e.hint = "Select a valid fallback with Tab."
				return
			}
			e.draft.FamilyFallback = e.entry
		case 'R':
			value, err := strconv.ParseFloat(e.entry, 64)
			if err != nil || !(value >= 0 && value <= 100) {
				e.hint = "Enter a percentage from 0 to 100."
				return
			}
			e.draft.AlternateThreshold = value
		case 'T':
			if err != nil || n < 1 || n > 86400 {
				e.hint = "Enter 1 to 86400 seconds."
				return
			}
			e.draft.MaxAgeSeconds = n
		case 'L':
			if e.entry != "" {
				for name := range strings.SplitSeq(e.entry, ",") {
					if !quotaLabel.MatchString(name) {
						e.hint = "Use comma-separated pool names without spaces."
						return
					}
				}
			}
			e.draft.Pools = e.entry
		}
	default:
		if key >= '0' && key <= '9' || e.field == 'R' && key == '.' ||
			e.field == 'L' && (nameCharacter(key, 1) || key == ',') ||
			e.field == 'G' && (key >= 'a' && key <= 'z' || key == '-') {
			e.entry += string(key)
			e.hint = ""
		}
		return
	}
	e.field, e.entry, e.hint = 0, "", ""
}

func (d *dashboard) policyPrompt() string {
	e := d.editor
	prompt := map[byte]string{
		'F': "Failed refreshes before switching (0 disables)",
		'L': "Pools separated by commas (empty for ordinary 5h)",
		'R': "Review 5h threshold (0-100)",
		'T': "Maximum pool age in seconds (1 to 86400)",
		'G': "Family fallback (Tab cycles)  same-family-first / same-account-first / strict-family",
	}[e.field]
	if e.field == 'F' && e.provider != agyID {
		prompt = "Failed refreshes or relay errors (0 disables)\nZAI switches first, then rechecks the old profile."
	}
	if e.hint != "" {
		prompt = e.hint
	}
	title := "Error failover and routing"
	if e.action == editAdvancedPolicy {
		title = "Error failover and routing"
	}
	return d.prompt(title, prompt, e.entry)
}

func (d *dashboard) advancedPolicyView(width, rows int) string {
	span := min(width, 76)
	width = span - 4
	p := d.editor.draft
	auth, pools, failures := "off", p.Pools, strconv.Itoa(p.FailureThreshold)
	if p.InvalidAuth {
		auth = "on"
	}
	if p.Pools == "" {
		pools = "none (ordinary 5h)"
	}
	if p.FailureThreshold == 0 {
		failures = "off"
	}
	fallback := "kill-switch"
	if p.ProxyFallback == manager.ProxyFallbackDirect {
		fallback = "direct"
	}
	title := "Error failover and routing"
	if p.QuotaPaused {
		title = "Error failover and routing / Quota rules paused"
	}
	const poolLabel = "P    Pick pools   L type   "
	poolLine := poolLabel + middle(pools, width-len(poolLabel))
	var lines []string
	review := fmt.Sprintf("R    Review 5h threshold   %g%%", p.AlternateThreshold)
	daemon := "O    Daemon policy         " + p.DaemonPolicy
	if rows < 12 {
		lines = append(lines,
			fmt.Sprintf("F Failures %-15s  A Bad login %s", failures, auth),
			poolLine,
			fmt.Sprintf("M Match %s  T Age %ds  +/- Pool %g%%", p.Match, p.MaxAgeSeconds, p.PoolThreshold))
		compactDaemon := "O Daemon " + p.DaemonPolicy
		compactReview := fmt.Sprintf("R Review 5h threshold %g%%", p.AlternateThreshold)
		if len(compactReview)+len(compactDaemon)+2 > width {
			compactReview = fmt.Sprintf("R Review 5h %g%%", p.AlternateThreshold)
		}
		review = clipped(compactReview, width-len(compactDaemon)-2) + "  " + compactDaemon
	} else {
		lines = append(lines,
			"F    Switch after failed checks "+failures,
			"A    Switch on bad login   "+auth,
			"K    Proxy fallback        "+fallback,
			poolLine,
			"M    Trigger on low pools  "+p.Match,
			fmt.Sprintf("T    Maximum pool age      %ds", p.MaxAgeSeconds),
			fmt.Sprintf("+/-  Pool threshold        %g%%", p.PoolThreshold))
	}
	lines = append(lines,
		review,
		"G    Family fallback       "+p.FamilyFallback,
	)
	if rows >= 12 {
		lines = append(lines, daemon)
	}
	return d.modal(title, lines, span, "Tab basic   S save changes   Esc cancel")
}
