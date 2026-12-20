package desktop

import (
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"
)

func (d *profileDialog) focus(gtx layout.Context) {
	if d.provider == "" {
		if pressed(gtx, key.NameUpArrow, 0) || pressed(gtx, key.NameDownArrow, 0) {
			next := 0
			if gtx.Focused(&d.providers[0]) {
				next = 1
			}
			gtx.Execute(key.FocusCmd{Tag: &d.providers[next]})
			return
		}
	} else {
		arrowOption(gtx, d.options[:len(d.optionsForMethod())])
		if d.hasHistory() {
			arrowOption(gtx, d.history[:])
		}
	}
	step := 0
	if pressed(gtx, key.NameTab, 0) {
		step = 1
	}
	if pressed(gtx, key.NameTab, key.ModShift) {
		step = -1
	}
	if step == 0 {
		return
	}
	var tags []any
	if d.provider == "" {
		tags = []any{&d.providers[0], &d.providers[1], &d.close}
	} else {
		if d.adding() {
			tags = append(tags, &d.back)
		}
		if d.needsName() {
			tags = append(tags, &d.name)
		}
		for i := range d.optionsForMethod() {
			tags = append(tags, &d.options[i])
		}
		if d.needsPath() {
			tags = append(tags, &d.path, &d.browse)
		}
		if d.hasHistory() {
			tags = append(tags, &d.history[0], &d.history[1])
		}
		tags = append(tags, &d.cancel, &d.apply, &d.close)
	}
	index := -1
	if step < 0 {
		index = 0
	}
	for i, tag := range tags {
		if gtx.Focused(tag) {
			index = i
			break
		}
	}
	gtx.Execute(key.FocusCmd{Tag: tags[(index+step+len(tags))%len(tags)]})
}

func arrowOption(gtx layout.Context, items []widget.Clickable) {
	for i := range items {
		if !gtx.Focused(&items[i]) {
			continue
		}
		switch {
		case pressed(gtx, key.NameLeftArrow, 0):
			i = (i + len(items) - 1) % len(items)
		case pressed(gtx, key.NameRightArrow, 0):
			i = (i + 1) % len(items)
		default:
			return
		}
		gtx.Execute(key.FocusCmd{Tag: &items[i]})
		items[i].Click()
		return
	}
}
