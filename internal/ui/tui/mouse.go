package tui

// SGR mouse reports contain the button and one-based coordinates. Parse
// split reads without buffering arbitrary terminal input. Ignore drags,
// release events and modified clicks so one press triggers one action.
type mouseReport struct {
	values  [3]int
	index   int
	digit   bool
	invalid bool
}

type mouseEvent struct {
	button, x, y int
}

func (r *mouseReport) add(ch byte) {
	if r.invalid {
		return
	}
	switch {
	case ch == ';' && r.index < 2 && r.digit:
		r.index++
		r.digit = false
	case ch >= '0' && ch <= '9' && r.values[r.index] < 10000:
		r.values[r.index] = 10*r.values[r.index] + int(ch-'0')
		r.digit = true
	default:
		r.invalid = true
	}
}

func (r mouseReport) finish(ch byte) (mouseEvent, bool) {
	button, x, y := r.values[0], r.values[1], r.values[2]
	if ch != 'M' || r.invalid || r.index != 2 || !r.digit ||
		x == 0 || y == 0 || (button != 0 && button != 64 && button != 65) {
		return mouseEvent{}, false
	}
	return mouseEvent{button, x - 1, y - 1}, true
}

func (d *dashboard) firstRow() int {
	return max(0, min(d.cursor-d.capacity()/2, len(d.rows)-d.capacity()))
}

func (d *dashboard) mouseAction(event mouseEvent) operation {
	x, y := event.x, event.y
	if x < 0 || y < 0 || x >= d.cols-1 || y >= d.height {
		return nil
	}
	if d.editor != nil {
		return d.policyMouse(event)
	}
	if d.login != nil {
		return d.loginMouse(event)
	}
	if d.panel.kind == panelRefill {
		return d.refillMouse(event)
	}
	if d.panel.kind == panelProxies {
		return d.proxyMouse(event)
	}
	if d.filterDraft != nil || d.panel.kind == panelRename || d.panel.kind == panelInterval || d.panel.kind == panelConfirm && d.panel.action == 'D' {
		if d.dialogHit(event) == -2 {
			return d.action(27)
		}
		return nil
	}
	switch event.button {
	case 64:
		return d.action(keyUp)
	case 65:
		return d.action(keyDown)
	case 0:
	default:
		return nil
	}
	if len(menus[d.panel.kind]) != 0 {
		if y == 0 {
			return d.clickMenuBar(x)
		}
		m := d.dropdown()
		i := m.first + y - 2
		if i >= m.first && i < m.end && x > m.left && x < m.left+m.span-1 {
			d.panel.offset = i
			return d.action('\r')
		}
		d.panel = panel{}
		return nil
	}
	if d.panel.kind != 0 {
		if d.panel.kind == menuFeatures {
			return d.featureMouse(event)
		}
		switch hit := d.dialogHit(event); hit {
		case -2:
			return d.action(27)
		case -1:
			return nil
		default:
			switch d.panel.kind {
			case panelExit:
				d.panel.offset = hit
			case panelConfirm, panelQuota:
				d.panel.offset = 1 - hit
			}
			return d.action('\r')
		}
	}
	switch {
	case y == 0:
		return d.clickMenuBar(x)
	case y == 3 && (len(d.rows) > 0 || d.query != ""):
		key := tableLayout(d.cols-1, d.extra).columnAt(x, orders[d.order])
		for i, order := range d.visibleOrders() {
			if order == key {
				d.reverse = d.order == i && !d.reverse
				d.order = i
				d.update(d.catalog())
				break
			}
		}
	case y >= 4 && y < 4+d.capacity():
		if i := d.firstRow() + y - 4; i < len(d.rows) {
			d.cursor, d.selectionLost, d.hiddenID = i, false, ""
		}
	}
	return nil
}
