package tui

import (
	"fmt"
	"time"
)

// Mouse input targets only rows and buttons that were actually displayed.
type refillLayout struct {
	top, first, count int
	confirm           bool
}

func creditTime(t *time.Time, compact bool) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	if compact {
		return t.UTC().Format("02/01/06 15:04")
	}
	return t.UTC().Format("2006-01-02 15:04")
}

func (d *dashboard) creditRows() int {
	// Reserve the frame, table header, selected credit or buttons and hint.
	width := min(94, max(minCols, d.cols)-1) - 4
	profile := wrapped([]string{"Profile  " + d.panel.name}, width)
	return max(1, d.height-5-len(profile))
}

func (d *dashboard) refillView(width int, now time.Time) string {
	v := &d.panel
	r := v.refill
	if r == nil {
		body := []string{"Profile  " + v.name, v.text}
		if d.busy {
			body[1] = d.footer(width, now, "")
			return d.dialog("Use reset credit", body, []string{"Hide"}, 0, "Esc hide   Operation continues")
		}
		return d.dialog("Use reset credit", body, []string{"Close"}, 0, "Enter or Esc close")
	}
	title := fmt.Sprintf("Use reset credit   %d/%d", v.offset+1, len(r.credits))
	span := min(94, width)
	inner := span - 4
	var lines []string
	line := func(text, style string) {
		lines = append(lines, d.paint(fmt.Sprintf("%-*s", inner, clipped(text, inner)), style))
	}
	for _, part := range wrapped([]string{"Profile  " + v.name}, inner) {
		line(part, "1")
	}
	compact := d.cols < 64
	size := 16
	if compact {
		size = 14
	}
	columns := func(mark, granted, expires string) string {
		return fmt.Sprintf("%s%-*s  %-*s  ", mark, size, granted, size, expires)
	}
	line(columns("  ", "GRANTED (UTC)", "EXPIRES (UTC)")+"CREDIT ID", "1")

	// Review replaces the selected ID with the confirmation buttons. All
	// credit rows stay in place so the exact expiry can still be compared.
	count := min(d.creditRows(), len(r.credits))
	first := max(0, min(v.offset-count/2, len(r.credits)-count))
	top := (d.height - len(lines) - count - 4) / 2
	r.layout = refillLayout{top: top + len(lines) + 1, first: first, count: count}
	for i := first; i < first+count; i++ {
		c := r.credits[i]
		mark, style := "  ", ""
		if i == v.offset {
			mark, style = "> ", "1;7"
		}
		expires := creditTime(c.ExpiresAt, compact)
		if c.ExpiresAt != nil && !c.ExpiresAt.After(now) {
			expires = "Expired"
		}
		row := columns(mark, creditTime(c.GrantedAt, compact), expires)
		line(row+middle(c.ID, inner-len(row)), style)
	}
	var hits []buttonHit
	hint := "Up/Down choose   Enter review   Esc cancel"
	switch {
	case r.expired(v.offset, now):
		line("Credit or preview expired. Check again.", "1;33")
		hint = "Esc close"
		if !r.review && r.until.After(now) {
			hint = "Up/Down choose another   Esc close"
		}
	case r.review:
		focus := 1
		if r.use {
			focus = 0
		}
		var buttons string
		buttons, hits = d.dialogButtons(span, r.layout.top+count, []string{"USE", "Cancel"}, focus)
		question := "Use this credit? This cannot be undone."
		if compact {
			question = "Use? This cannot be undone."
		}
		lines = append(lines, d.paint(question, "1;33")+buttons[len(question):])
		r.layout.confirm = true
		hint = "Tab or Left/Right select   Enter confirm   Esc cancel"
		if len(hint) > width {
			hint = "Tab select   Enter confirm   Esc cancel"
		}
	default:
		line("Selected  "+middle(r.credits[v.offset].ID, inner-10), "")
	}
	frame := d.modal(title, lines, span, hint)
	d.dialogLayout.buttons = hits
	return frame
}

func (d *dashboard) refillMouse(event mouseEvent) operation {
	r := d.panel.refill
	button := d.dialogHit(event)
	if button == -2 || r == nil && button == 0 {
		return d.refillKey(27)
	}
	if r != nil && r.review {
		if r.layout.confirm && (button == 0 || button == 1) {
			r.use = button == 0
			return d.refillKey('\r')
		}
		return nil
	}
	switch event.button {
	case 64:
		return d.refillKey(keyUp)
	case 65:
		return d.refillKey(keyDown)
	case 0:
		frame := d.dialogLayout
		if r != nil && event.x > frame.left && event.x < frame.left+frame.span-1 {
			if row := event.y - r.layout.top; row >= 0 && row < r.layout.count {
				d.panel.offset = r.layout.first + row
			}
		}
	}
	return nil
}
