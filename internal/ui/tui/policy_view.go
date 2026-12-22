package tui

import "fmt"

func (d *dashboard) policyView(width, rows int) string {
	e := d.editor
	switch {
	case e.provider == agyID:
		p := e.draft
		state := "enabled"
		if p.QuotaPaused {
			state = "paused"
		}
		return d.modal("AGY switching and quota", []string{
			"W    Mode           " + p.Mode,
			"P    Strategy       " + strategyLabel(p.Strategy),
			"B    Quota rules    " + state,
			fmt.Sprintf("+/-  Gemini         %g%%", p.Threshold),
			fmt.Sprintf("[/]  Claude / GPT   %g%%", p.AlternateThreshold),
			"",
			"Both 5h and weekly limits apply.",
			"Auto uses Gemini. Manual override --family other",
		}, min(width, 60), "S save   Esc cancel")
	case e.preset != nil:
		return d.presetView(width)
	case e.field != 0:
		return d.policyPrompt()
	case e.picker != nil:
		return d.poolView(width, rows)
	default:
		return d.advancedPolicyView(width, rows)
	}
}

func (d *dashboard) policyMouse(event mouseEvent) operation {
	e := d.editor
	hit := d.dialogHit(event)
	switch {
	case hit == -2:
		return d.policyKey(27)
	case e.preset != nil:
		return d.presetMouse(event, hit)
	case e.picker != nil:
		d.poolMouse(event)
	}
	return nil
}
