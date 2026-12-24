package desktop

import (
	"image"
	"image/color"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
)

func (ui *nativeUI) brand(gtx layout.Context) layout.Dimensions {
	menu := &ui.accounts.trigger
	return row(18, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Dp(118)
		return row(10, ui.mark, ui.strong("Z AI Hub", 19, ui.theme.Fg))(gtx)
	}, func(gtx layout.Context) layout.Dimensions {
		return menu.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			bg, edge, c := ui.surface, ui.surface, ui.theme.Fg
			if ui.accounts.menu != nil && ui.accounts.menu.anchor == nil || menu.Hovered() {
				bg, edge, c = ui.hover, ui.line, ui.green
			}
			if gtx.Focused(menu) {
				edge = ui.blue
			}
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp("Accounts").Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			return surface(gtx, bg, edge, 6, padded(10, 5, row(7, glyph(ui.icons.people, 17, c), ui.strong("Accounts", 14, c), ui.label("F2", 12, ui.muted), glyph(ui.icons.down, 16, ui.muted))))
		})
	})(gtx)
}

// Paint the overlay after the dashboard. Separate hit areas for the backdrop
// and the panel keep clicks on padding from reaching underlying controls.
func (ui *nativeUI) accountOverlay(gtx layout.Context) {
	c := &ui.accounts
	if c.menu != nil {
		gtx.Event(pointer.Filter{Target: &c.outside, Kinds: pointer.Press})
	}
	c.outside.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if c.dialog != nil {
			paint.Fill(gtx.Ops, color.NRGBA{A: 185})
		}
		pointer.CursorDefault.Add(gtx.Ops)
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
	if m := c.menu; m != nil {
		window := gtx.Constraints.Max
		pos := image.Pt(gtx.Dp(154), gtx.Dp(48))
		width := gtx.Dp(344)
		if m.selection == "" {
			width = gtx.Dp(228)
		}
		if m.anchor != nil {
			pos = *m.anchor
			width = gtx.Dp(310)
		}
		margin := gtx.Dp(5)
		gtx.Constraints.Max.X = min(width, window.X-2*margin)
		gtx.Constraints.Max.Y -= 2 * margin
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
		// Measure the actual menu before positioning it. Fonts and display
		// scaling can otherwise push the last actions below the window.
		ops := op.Record(gtx.Ops)
		dims := m.body.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return surface(gtx, ui.bar, rgb(0x51575e), 8, padded(6, 6, ui.menuView))
		})
		draw := ops.Stop()
		if m.anchor != nil && pos.X+dims.Size.X+margin > window.X {
			pos.X -= dims.Size.X
		}
		pos.X = max(margin, min(pos.X, window.X-dims.Size.X-margin))
		pos.Y = max(margin, min(pos.Y, window.Y-dims.Size.Y-margin))
		defer op.Offset(pos).Push(gtx.Ops).Pop()
		draw.Add(gtx.Ops)
	} else if d := c.dialog; d != nil {
		layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Max.X = min(gtx.Dp(494), gtx.Constraints.Max.X-gtx.Dp(24))
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return d.body.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return surface(gtx, ui.surface, rgb(0x50565d), 11, padded(21, 17, ui.formView))
			})
		})
	}
}

func (ui *nativeUI) menuView(gtx layout.Context) layout.Dimensions {
	m := ui.accounts.menu
	var children []layout.FlexChild
	for i, item := range m.items {
		if m.selection != "" && i == m.profileStart {
			if i > 0 {
				children = append(children, layout.Rigid(ui.menuSeparator))
			}
			children = append(children, layout.Rigid(padded(10, 6, ui.strong(m.selection, 12, ui.blue))))
		}
		if item.kind == "remove" || m.anchor != nil && item.kind == "relogin" {
			children = append(children, layout.Rigid(ui.menuSeparator))
		}
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			bg, fg, hint := ui.bar, ui.theme.Fg, item.shortcut
			if item.kind == "remove" {
				fg = ui.red
			}
			if m.index == i {
				bg = ui.selectedFill
				if item.kind != "remove" {
					fg = ui.green
				}
			}
			if item.reason != "" {
				bg, fg, hint = ui.bar, ui.muted, item.reason
			}
			entry := func(gtx layout.Context) layout.Dimensions {
				return surface(gtx, bg, bg, 5, padded(10, 5, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(9)}.Layout(gtx,
						layout.Rigid(glyph(item.icon, 16, fg)),
						layout.Flexed(1, ui.label(item.title, 14, fg)),
						layout.Rigid(ui.label(hint, 12, ui.muted)),
					)
				}))
			}
			if item.reason != "" {
				return entry(gtx)
			}
			return item.click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				semantic.Button.Add(gtx.Ops)
				semantic.LabelOp(item.title).Add(gtx.Ops)
				return entry(gtx)
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (ui *nativeUI) menuSeparator(gtx layout.Context) layout.Dimensions {
	h := gtx.Dp(4)
	fillRect(gtx, image.Rect(h, h, gtx.Constraints.Max.X-h, h+1), 0, ui.line)
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, h*2+1)}
}

func (ui *nativeUI) empty(gtx layout.Context) layout.Dimensions {
	if ui.accounts.dialog != nil {
		return layout.Dimensions{Size: gtx.Constraints.Max}
	}
	if ui.busy != "" {
		return layout.Center.Layout(gtx, ui.strong("Loading profiles…", 16, ui.muted))
	}
	if ui.err != "" {
		return layout.Center.Layout(gtx, ui.strong("Profile list unavailable", 17, ui.muted))
	}
	return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle, Gap: gtx.Dp(10)}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return surface(gtx, ui.selectedFill, rgb(0x335841), 15, padded(14, 14, glyph(ui.icons.add, 30, ui.green)))
			}),
			layout.Rigid(ui.strong("No profiles yet", 21, ui.theme.Fg)),
			layout.Rigid(ui.label("Sign in to Codex or Antigravity, or import a saved login.", 14, ui.muted)),
			layout.Rigid(padded(0, 7, row(10,
				ui.button(&ui.accounts.login, ui.icons.add, "Sign in", true, true),
				ui.button(&ui.accounts.importLogin, ui.icons.folder, "Import profile", false, true),
			))),
		)
	})
}
