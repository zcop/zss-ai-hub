package desktop

import (
	"strings"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// Search is local. The provider summaries and the next switch target always
// come from the full snapshot, including profiles outside the search.
func (ui *nativeUI) filterProfiles() {
	query := strings.ToLower(strings.TrimSpace(ui.filter.Text()))
	ui.visible = nil
	var regular []*nativeAccount
	for i := range ui.data.Accounts {
		p := &ui.data.Accounts[i]
		if query == "" || strings.Contains(strings.ToLower(p.Name), query) || strings.Contains(strings.ToLower(p.Provider), query) {
			if p.Priority {
				ui.visible = append(ui.visible, p)
			} else {
				regular = append(regular, p)
			}
		}
	}
	// Preserve catalog order within each group and keep the manager's Next.
	ui.visible = append(ui.visible, regular...)
	ui.sortProfiles()
	if ui.selectedAccount() == nil {
		ui.selected = profileRef{}
		ui.list.Position = layout.Position{}
		if len(ui.visible) > 0 {
			ui.selected = ui.visible[0].ref()
		}
	}
}

func (ui *nativeUI) updateFilter(gtx layout.Context) {
	if len(ui.data.Accounts) == 0 {
		return
	}
	if pressed(gtx, "F", key.ModCtrl) {
		gtx.Execute(key.FocusCmd{Tag: &ui.filter})
		ui.filter.SetCaret(ui.filter.Len(), 0)
	}
	previous := ui.filter.Text()
	changed := false
	for {
		event, ok := ui.filter.Update(gtx)
		if !ok {
			break
		}
		switch event.(type) {
		case widget.ChangeEvent:
			changed = true
		case widget.SubmitEvent:
			gtx.Execute(key.FocusCmd{})
		}
	}
	if ui.clearFilter.Clicked(gtx) || pressed(gtx, key.NameEscape, 0) || pressed(gtx, "G", key.ModCtrl) {
		ui.filter.SetText("")
		gtx.Execute(key.FocusCmd{})
		changed = true
	}
	if changed && ui.filter.Text() != previous {
		ui.list.Position = layout.Position{}
		ui.filterProfiles()
	}
}

func (ui *nativeUI) navigateRows(gtx layout.Context) {
	if len(ui.visible) == 0 || gtx.Focused(&ui.filter) {
		return
	}
	pos := ui.list.Position
	page := max(1, pos.Count-1)
	step := 0
	switch {
	case pressed(gtx, key.NameUpArrow, 0), pressed(gtx, "K", 0):
		step = -1
	case pressed(gtx, key.NameDownArrow, 0), pressed(gtx, "J", 0):
		step = 1
	case pressed(gtx, key.NamePageUp, 0):
		step = -page
	case pressed(gtx, key.NamePageDown, 0):
		step = page
	case pressed(gtx, key.NameHome, 0):
		step = -len(ui.visible)
	case pressed(gtx, key.NameEnd, 0):
		step = len(ui.visible)
	default:
		return
	}
	for i, p := range ui.visible {
		if p.ref() != ui.selected {
			continue
		}
		to := min(len(ui.visible)-1, max(0, i+step))
		ui.selected = ui.visible[to].ref()
		gtx.Execute(key.FocusCmd{})
		switch {
		case to <= pos.First:
			ui.list.ScrollTo(to)
		case to >= pos.First+page:
			ui.list.ScrollTo(max(0, to-page+1))
		}
		return
	}
}

func (ui *nativeUI) search(gtx layout.Context) layout.Dimensions {
	if len(ui.data.Accounts) == 0 {
		return layout.Dimensions{}
	}
	maxWidth := gtx.Dp(235)
	if gtx.Constraints.Max.X < gtx.Dp(820) {
		maxWidth = gtx.Dp(170)
	}
	width := min(maxWidth, gtx.Constraints.Max.X)
	gtx.Constraints.Min.X, gtx.Constraints.Max.X = width, width
	edge := ui.line
	if gtx.Focused(&ui.filter) {
		edge = ui.green
	}
	return surface(gtx, ui.surface, edge, 6, padded(10, 7, func(gtx layout.Context) layout.Dimensions {
		editor := material.Editor(ui.theme, &ui.filter, "Find profile or provider")
		editor.TextSize = 13
		editor.HintColor = ui.muted
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(7)}.Layout(gtx,
			layout.Rigid(glyph(ui.icons.search, 16, ui.muted)),
			layout.Flexed(1, editor.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if ui.filter.Len() == 0 {
					return ui.label("Ctrl+F", 12, ui.muted)(gtx)
				}
				return ui.clearFilter.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					semantic.Button.Add(gtx.Ops)
					semantic.LabelOp("Clear search").Add(gtx.Ops)
					pointer.CursorPointer.Add(gtx.Ops)
					return glyph(ui.icons.close, 16, ui.theme.Fg)(gtx)
				})
			}),
		)
	}))
}
