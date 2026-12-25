package tui

import (
	"context"
	"fmt"
	"strings"

	"zss.local/zai/internal/manager"
)

// Keep a draft independent of the periodic catalog read. Send only edited
// fields so a concurrent CLI change to another setting survives a save.
type policyEditor struct {
	provider string
	original manager.SwitchPolicy
	draft    manager.SwitchPolicy
	advanced bool
	field    byte
	entry    string
	hint     string
	picker   *poolPicker
	preset   *presetEditor
	action   byte
}

// The single-setting commands in Switching and quota apply immediately.
// Multi-field editors keep a local draft until Enter or S.
func (d *dashboard) openPolicySetting(action byte) operation {
	selected, _ := d.selected()
	if selected.Provider == "" {
		selected.Provider = "codex"
	}
	_, policy, _ := d.selectedSwitch()
	if selected.Provider == agyID {
		switch action {
		case editPreset, editDaemonPolicy, editAdvancedPolicy:
			d.message = "This setting is Codex only. Use F for AGY quota settings."
			return nil
		}
	}
	if policy == nil || selected.Provider == agyID && policy.Mode == "" {
		d.message = "Switch policy is unavailable. Try again after the next redraw."
		return nil
	}
	e := &policyEditor{provider: selected.Provider, original: *policy, draft: *policy, action: action}
	d.editor = e
	switch action {
	case editMode:
		e.toggleMode()
	case editQuotaPause:
		e.draft.QuotaPaused = !e.draft.QuotaPaused
	case editDaemonPolicy:
		e.advancedKey('O')
	case editAdvancedPolicy:
		e.advancedKey('R')
		return nil
	case editPreset:
		d.panel.scroll = 0
		e.preset = &presetEditor{cursor: 1}
		return nil
	default:
		if e.provider != agyID {
			d.openQuotaPicker()
		}
		return nil
	}
	return d.savePolicy()
}

func (d *dashboard) openQuotaPicker() {
	e := d.editor
	var profiles []manager.Profile
	for _, p := range d.catalog() {
		if p.Provider == e.provider {
			profiles = append(profiles, p)
		}
	}
	var defaults []string
	if e.provider == agyID {
		defaults = []string{"gemini", "other"}
	}
	e.picker = newPoolPicker(profiles, e.original.Pools, e.draft.Pools, defaults...)
	if !e.advanced && len(e.picker.names) == 0 {
		// The built-in Codex families are available before the first check.
		e.picker.names = []string{"codex", "review"}
	}
}

func (d *dashboard) policyKey(key byte) operation {
	e := d.editor
	if e == nil {
		return d.openPolicySetting(key)
	}
	switch {
	case e.preset != nil:
		return d.presetKey(key)
	case e.action == editAdvancedPolicy:
		return d.routingKey(key)
	case e.field != 0:
		e.edit(key)
		return nil
	case e.provider == agyID:
		return d.agyPolicyKey(key)
	case e.advanced && e.picker != nil:
		e.poolKey(key, d.cols-1, d.height)
		return nil
	}
	switch key {
	case '\t', keyLeft, keyRight:
		e.advanced = !e.advanced
		if e.advanced {
			e.picker = nil
		} else {
			d.openQuotaPicker()
		}
	case 27:
		d.editor = nil
		d.message = "Policy edit canceled."
	case 's', 'S', '\r', '\n':
		return d.savePolicy()
	default:
		if e.advanced && (key == 'p' || key == 'P') {
			d.openQuotaPicker()
		} else if e.advanced {
			e.advancedKey(key)
		} else {
			e.quotaKey(key, d.cols-1, d.height)
		}
	}
	return nil
}

func (d *dashboard) savePolicy() operation {
	e := d.editor
	d.editor = nil
	// In the checklist +/- edits the displayed rule. Discard changes to the
	// hidden rule if the user changed their pool selection before saving.
	if e.provider != agyID && e.picker != nil && !e.advanced {
		if e.draft.Pools == "" {
			e.draft.PoolThreshold, e.draft.Match = e.original.PoolThreshold, e.original.Match
		} else {
			e.draft.Threshold = e.original.Threshold
		}
	}
	if e.draft == e.original {
		d.message = "Policy unchanged."
		return nil
	}
	d.busy, d.message = true, "Saving policy..."
	if e.provider != agyID {
		d.policy = nil
	}
	return d.profileAction(e.provider, e.save)
}

func (e *policyEditor) toggleMode() {
	if e.draft.Mode == "auto" {
		e.draft.Mode = "manual"
	} else {
		e.draft.Mode = "auto"
	}
}

func (e *policyEditor) quotaKey(key byte, width, rows int) {
	p := &e.draft
	switch key {
	case 'b', 'B':
		p.QuotaPaused = !p.QuotaPaused
	case 'w', 'W':
		e.toggleMode()
	case 'm', 'M':
		if p.Pools != "" {
			e.advancedKey('M')
		}
	case 'p', 'P':
		if p.Strategy == "smart" {
			p.Strategy = "flat"
		} else {
			p.Strategy = "smart"
		}
	case '+', '=', '-':
		threshold := &p.Threshold
		if p.Pools != "" {
			threshold = &p.PoolThreshold
		} else if e.provider == agyID {
			return
		}
		adjustThreshold(threshold, key)
	case '[':
		if p.MaxAgeSeconds > 300 {
			p.MaxAgeSeconds = max(300, p.MaxAgeSeconds-300)
		}
	case ']':
		p.MaxAgeSeconds = min(86400, p.MaxAgeSeconds+300)
	default:
		e.poolKey(key, width, rows)
		p.Pools = e.picker.selection()
	}
}

func adjustThreshold(value *float64, key byte) {
	if key == '-' {
		*value = max(0, *value-5)
	} else if *value < 95 {
		// At 100% even a full standby fails the remaining > threshold rule.
		*value = min(95, *value+5)
	}
}

func (e *policyEditor) save(ctx context.Context, m *manager.Manager) string {
	var changes manager.PolicyOptions
	if e.original.Mode != e.draft.Mode {
		changes.Mode = e.draft.Mode
	}
	if strategyLabel(e.original.Strategy) != strategyLabel(e.draft.Strategy) {
		changes.Strategy = e.draft.Strategy
	}
	if e.original.Threshold != e.draft.Threshold {
		changes.Threshold = &e.draft.Threshold
	}
	if e.original.AlternateThreshold != e.draft.AlternateThreshold {
		changes.AlternateThreshold = &e.draft.AlternateThreshold
	}
	if e.original.FamilyFallback != e.draft.FamilyFallback {
		changes.FamilyFallback = e.draft.FamilyFallback
	}
	if e.original.DaemonPolicy != e.draft.DaemonPolicy {
		changes.DaemonPolicy = e.draft.DaemonPolicy
	}
	if e.original.ProxyFallback != e.draft.ProxyFallback {
		changes.ProxyFallback = e.draft.ProxyFallback
	}
	if e.original.QuotaPaused != e.draft.QuotaPaused {
		changes.QuotaPaused = &e.draft.QuotaPaused
	}
	if e.original.FailureThreshold != e.draft.FailureThreshold {
		changes.FailureThreshold = &e.draft.FailureThreshold
	}
	if e.original.InvalidAuth != e.draft.InvalidAuth {
		changes.InvalidAuth = &e.draft.InvalidAuth
	}
	if e.original.Pools != e.draft.Pools {
		var pools []string
		if e.draft.Pools != "" {
			pools = strings.Split(e.draft.Pools, ",")
		}
		changes.Pools = &pools
	}
	if e.original.Match != e.draft.Match {
		changes.Match = e.draft.Match
	}
	if e.original.PoolThreshold != e.draft.PoolThreshold {
		changes.PoolThreshold = &e.draft.PoolThreshold
	}
	if e.original.MaxAgeSeconds != e.draft.MaxAgeSeconds {
		changes.MaxAgeSeconds = &e.draft.MaxAgeSeconds
	}
	saved, err := m.UpdatePolicyOptions(ctx, changes)
	if err != nil {
		return "Policy save failed. Reopen with F to check settings."
	}
	switch e.action {
	case editMode:
		return "Switch mode set to " + saved.Mode + "."
	case editQuotaPause:
		if saved.QuotaPaused {
			return "Quota policy paused."
		}
		return "Quota policy enabled."
	case editAdvancedPolicy:
		return "Saved advanced routing."
	}
	if e.provider == agyID {
		if saved.QuotaPaused {
			return "Saved AGY policy - quota rules paused."
		}
		if saved.Pools != "" {
			return fmt.Sprintf("Saved AGY pools - %s at %g%%, max age %ds", agyPoolLabels(saved), saved.PoolThreshold, saved.MaxAgeSeconds)
		}
		return fmt.Sprintf("Saved AGY policy - %s, %s, Gemini %g%%, Claude/GPT %g%%", saved.Mode, strategyLabel(saved.Strategy), saved.Threshold, saved.AlternateThreshold)
	}
	if changes.DaemonPolicy != "" {
		return "Saved daemon policy - " + saved.DaemonPolicy
	}
	if saved.QuotaPaused {
		return fmt.Sprintf("Saved policy - quota rules paused, %s, %s", saved.Mode, strategyLabel(saved.Strategy))
	}
	if changes.AlternateThreshold != nil || changes.FamilyFallback != "" {
		return fmt.Sprintf("Saved policy - Review %g%%, %s", saved.AlternateThreshold, saved.FamilyFallback)
	}
	if saved.Pools != "" {
		return fmt.Sprintf("Saved policy - %s, %s, %s pool at %g%%", saved.Mode, strategyLabel(saved.Strategy), saved.Match, saved.PoolThreshold)
	}
	return fmt.Sprintf("Saved policy - %s, %s, 5h threshold %g%%", saved.Mode, strategyLabel(saved.Strategy), saved.Threshold)
}
