package desktop

import (
	"runtime"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
)

func contextPress(gtx layout.Context, tag event.Tag) (pointer.Event, bool) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
		if !ok {
			return pointer.Event{}, false
		}
		e, ok := ev.(pointer.Event)
		if !ok || e.Source != pointer.Mouse {
			continue
		}
		if e.Buttons == pointer.ButtonSecondary ||
			runtime.GOOS == "darwin" && e.Buttons == pointer.ButtonPrimary && e.Modifiers.Contain(key.ModCtrl) {
			return e, true
		}
	}
}

// Gio reports coordinates relative to each event target. Take the window
// position from the dashboard and use the row hit test for the profile ID,
// so scrolling, compact layout and display scaling require no row math.
func (ui *nativeUI) contextInput(gtx layout.Context) bool {
	press, clicked := contextPress(gtx, &ui.rows)
	if !clicked || ui.busy != "" || ui.proxy != nil || ui.accounts.menu != nil || ui.accounts.dialog != nil {
		return false
	}
	for _, p := range ui.visible {
		row := ui.rows[p.ref()]
		if row == nil {
			continue
		}
		e, ok := contextPress(gtx, row)
		if !ok || press.PointerID != e.PointerID || press.Time != e.Time {
			continue
		}
		ui.selected = p.ref()
		gtx.Execute(key.FocusCmd{})
		at := press.Position.Round()
		m := &accountMenu{anchor: &at}
		ui.addProfileChoices(m, p)
		ui.accounts.menu = m
		return true
	}
	return false
}
