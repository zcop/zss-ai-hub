package tui

import (
	"fmt"
	"strconv"
	"strings"

	"zss.local/zai/internal/manager"
)

func (d *dashboard) agyPolicyKey(key byte) operation {
	e := d.editor
	switch key {
	case 27:
		d.editor, d.message = nil, "Policy edit canceled."
	case 's', 'S', '\r', '\n':
		return d.savePolicy()
	case '\t', keyLeft, keyRight:
		if e.picker == nil {
			d.openQuotaPicker()
		} else {
			e.picker = nil
		}
	default:
		if e.picker != nil {
			switch key {
			case 't', 'T':
				e.advancedKey(key)
			case 'w', 'W', 'b', 'B', 'p', 'P':
				return nil
			default:
				e.quotaKey(key, d.cols-1, d.height)
			}
			return nil
		}
		switch key {
		case 'u', 'U':
			switch d.agyUse(e.draft) {
			case "gemini":
				e.draft.Pools = "other"
			case "other":
				e.draft.Pools = "gemini,other"
			default:
				e.draft.Pools = "gemini"
			}
		case 'w', 'W', 'p', 'P', 'b', 'B':
			e.quotaKey(key, d.cols-1, d.height)
		case 'f', 'F', 'a', 'A', 'g', 'G':
			e.advancedKey(key)
		case '+', '=', '-':
			if e.draft.Pools != "" {
				adjustThreshold(&e.draft.PoolThreshold, key)
			} else {
				adjustThreshold(&e.draft.Threshold, key)
			}
		case '[':
			if e.draft.Pools == "" {
				adjustThreshold(&e.draft.AlternateThreshold, '-')
			}
		case ']':
			if e.draft.Pools == "" {
				adjustThreshold(&e.draft.AlternateThreshold, '+')
			}
		}
	}
	return nil
}

func (d *dashboard) agyUse(p manager.SwitchPolicy) string {
	if p.Pools == "" {
		return d.agyFamily()
	}
	return p.Pools
}

func (d *dashboard) agyUseLabel(p manager.SwitchPolicy) string {
	switch d.agyUse(p) {
	case "gemini":
		return "Gemini"
	case "other":
		return "Other (Claude/GPT)"
	case "gemini,other":
		return "Both (Gemini + Claude/GPT)"
	default:
		return "Custom pools"
	}
}

const agyZeroRule = "0% requires a confirmed quota rejection."

func agyPoolTrigger(p manager.SwitchPolicy) string {
	switch {
	case p.PoolThreshold == 0:
		return agyZeroRule
	case !strings.Contains(p.Pools, ","):
		return "Watch the selected pool's 5h and weekly quota."
	case p.Match == "all":
		return "Switch when all selected pools are low."
	default:
		return "Any pool low. All must be ready on standby."
	}
}

func (d *dashboard) agyPolicyView(width, rows int) string {
	p := d.editor.draft
	state, auth, failures := "on", "off", "off"
	if p.QuotaPaused {
		state = "paused"
	}
	if p.InvalidAuth {
		auth = "on"
	}
	if p.FailureThreshold > 0 {
		failures = strconv.Itoa(p.FailureThreshold)
	}
	span := min(width, 66)
	use := "U    Use             " + d.agyUseLabel(p)
	limit := fmt.Sprintf("+/- Gemini %g%%   [/] Claude / GPT %g%%", p.Threshold, p.AlternateThreshold)
	rule := "Selected family, 5h or weekly."
	if p.Pools != "" {
		limit = fmt.Sprintf("+/-  Threshold       %g%% (5h or weekly)", p.PoolThreshold)
		rule = agyPoolTrigger(p)
	} else if p.Threshold == 0 || p.AlternateThreshold == 0 {
		rule = agyZeroRule
	}
	lines := []string{
		fmt.Sprintf("W Mode %s   P %s   B Quota %s", p.Mode, strategyLabel(p.Strategy), state),
		use, limit, rule,
		"F Failures " + failures + "   A Login or verify " + auth,
		"G Route fallback  " + p.FamilyFallback,
	}
	if rows >= 12 {
		lines = []string{
			"W    Mode            " + p.Mode,
			"P    Strategy        " + strategyLabel(p.Strategy),
			"B    Quota rules     " + state,
			use, limit, rule,
		}
		if p.Pools != "" && rows >= 13 {
			lines = append(lines, "Pool rule  "+middle(agyPoolLabels(p), span-15))
		}
		lines = append(lines, "F    Failed checks   "+failures,
			"A    Login or verify "+auth, "G    Route fallback  "+p.FamilyFallback)
	}
	return d.modal("AGY switching and quota", lines, span, "U family   Tab pools   S save   Esc cancel")
}
