package tui

import (
	"fmt"

	"zss.local/zai/internal/manager"
)

// The saved copy identifies the exact endpoint revision under review.
type proxyEndpointEditor struct {
	original, draft manager.ProxyEndpoint
	focus           int
	number, review  bool
}

func newProxyEndpointEditor(endpoint manager.ProxyEndpoint) *proxyEndpointEditor {
	return &proxyEndpointEditor{original: endpoint, draft: endpoint}
}

func (e *proxyEndpointEditor) fields() []proxyField {
	if e.draft.Pool == "dynamic" {
		return []proxyField{proxyPool, proxyConcurrent, proxyEnabled}
	}
	return []proxyField{proxyPool, proxySeats, proxyConcurrent, proxyEnabled}
}

func (d *dashboard) proxyEndpointKey(key byte) operation {
	v := d.panel.proxies
	e := v.editor
	if key == 27 {
		v.resetPage()
		if e.review {
			e.review = false
		} else {
			v.editor, v.button = nil, 3
			d.panel.scroll = 0
		}
		return nil
	}
	p := &e.draft
	if e.review {
		if !v.rendered {
			return nil
		}
		switch key {
		case keyLeft, keyRight, '\t', keyBackTab:
			v.button = 1 - v.button
		case '\r', '\n':
			if v.button == 1 {
				e.review = false // Cancel discards the draft. Escape goes back one step.
				return d.proxyEndpointKey(27)
			}
			e.review, v.rendered = false, false
			return d.saveProxyEndpoint(e.original, p.Pool, p.Seats, p.MaxConcurrent, p.Enabled)
		}
		return nil
	}

	fields := e.fields()
	field := fields[e.focus]
	v.message = ""
	switch key {
	case keyDown, '\t', keyUp, keyBackTab:
		step := 1
		if key == keyUp || key == keyBackTab {
			step = -1
		}
		e.focus, e.number = (e.focus+step+len(fields))%len(fields), false
	case keyPageUp, keyPageDown, keyHome, keyEnd:
		d.scrollDialog(key)
	case '\r', '\n':
		switch {
		case p.Seats < e.original.Members:
			v.message = fmt.Sprintf("Keep at least %d seats for current members.", e.original.Members)
		case *p == e.original:
			v.message = "No policy changes."
		default:
			e.review, e.number = true, false
			v.button, v.rendered = 1, false
		}
	default:
		switch field {
		case proxyPool:
			pool := proxyChoice(key, p.Pool, proxyPools)
			if pool != p.Pool && e.original.Members > 0 {
				v.message = "Reassign members before changing pools."
				break
			}
			p.Pool = pool
			if pool == "dynamic" {
				p.Seats = e.original.Seats
			}
		case proxySeats, proxyConcurrent:
			v.message = proxyNumber(key, field, &p.Seats, &p.MaxConcurrent, &e.number)
		case proxyEnabled:
			if key == keyLeft || key == keyRight || key == ' ' {
				p.Enabled = !p.Enabled
			}
		}
	}
	return nil
}

func (d *dashboard) proxyEndpointMouse(event mouseEvent, button int) operation {
	v := d.panel.proxies
	e := v.editor
	if button >= 0 {
		if e.review {
			v.button = button
		} else if button == 1 {
			return d.proxyEndpointKey(27)
		}
		return d.proxyEndpointKey('\r')
	}
	l := d.dialogLayout
	row := event.y - l.top - v.rowTop
	if e.review || row < 0 || row >= min(len(e.fields()), d.height-5) ||
		event.x <= l.left || event.x >= l.left+l.span-1 {
		return nil
	}
	e.focus, e.number = v.first+row, false
	if event.x >= l.left+22 {
		if event.x == l.left+22 {
			return d.proxyEndpointKey(keyLeft)
		}
		return d.proxyEndpointKey(keyRight)
	}
	return nil
}
