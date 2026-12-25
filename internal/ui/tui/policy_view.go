package tui

func (d *dashboard) policyView(width, rows int) string {
	e := d.editor
	switch {
	case e.preset != nil:
		return d.presetView(width)
	case e.field != 0:
		return d.policyPrompt()
	case e.picker != nil:
		return d.poolView(width, rows)
	case e.provider == agyID:
		return d.agyPolicyView(width, rows)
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
	case e.picker != nil && e.field == 0:
		d.poolMouse(event)
	}
	return nil
}
