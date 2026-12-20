package desktop

import (
	"image/color"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

func (ui *nativeUI) paragraph(value string, c color.NRGBA) layout.Widget {
	label := material.Label(ui.theme, 13, value)
	label.Color = c
	return label.Layout
}

func (ui *nativeUI) iconButton(click *widget.Clickable, icon *widget.Icon, label string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp(label).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			bg, c := ui.surface, ui.muted
			if click.Hovered() || gtx.Focused(click) {
				bg, c = ui.hover, ui.blue
			}
			return surface(gtx, bg, bg, 5, padded(5, 5, glyph(icon, 18, c)))
		})
	}
}

func (ui *nativeUI) formTitle(gtx layout.Context) layout.Dimensions {
	d := ui.accounts.dialog
	var items []layout.FlexChild
	if d.adding() && d.provider != "" && ui.busy == "" {
		items = append(items, layout.Rigid(ui.iconButton(&d.back, ui.icons.back, "Choose another provider")))
	}
	items = append(items, layout.Flexed(1, ui.strong(d.title(), 20, ui.theme.Fg)))
	if d.provider != "" {
		items = append(items, layout.Rigid(row(6, ui.providerIcon(d.provider), ui.strong(nativeTitle(d.provider), 14, ui.muted))))
	}
	if ui.busy == "" {
		items = append(items, layout.Rigid(ui.iconButton(&d.close, ui.icons.close, "Close")))
	}
	return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(9)}.Layout(gtx, items...)
}

func (ui *nativeUI) providerChoice(index int, provider, title, info, shortcut string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		button := &ui.accounts.dialog.providers[index]
		return button.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp(title).Add(gtx.Ops)
			bg, edge := ui.bar, ui.line
			if button.Hovered() || gtx.Focused(button) {
				bg, edge = ui.hover, ui.green
			}
			return surface(gtx, bg, edge, 8, padded(15, 13, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(14)}.Layout(gtx,
					layout.Rigid(ui.providerIcon(provider)),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(3)}.Layout(gtx,
							layout.Rigid(ui.strong(title, 15, ui.theme.Fg)),
							layout.Rigid(ui.label(info, 13, ui.muted)))
					}),
					layout.Rigid(ui.badge(shortcut, ui.muted, ui.surface)),
					layout.Rigid(glyph(ui.icons.forward, 18, ui.muted)))
			}))
		})
	}
}

func (ui *nativeUI) formField(label string, field *widget.Editor, hint string, browse bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		edge := ui.line
		if gtx.Focused(field) {
			edge = ui.green
		}
		editor := material.Editor(ui.theme, field, hint)
		editor.TextSize = 14
		editor.HintColor = ui.muted
		input := func(gtx layout.Context) layout.Dimensions {
			return surface(gtx, ui.theme.Bg, edge, 6, padded(10, 8, editor.Layout))
		}
		fields := []layout.FlexChild{layout.Flexed(1, input)}
		if browse {
			fields = append(fields, layout.Rigid(ui.button(&ui.accounts.dialog.browse, ui.icons.folder, "Browse", false, true)))
		}
		return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(5)}.Layout(gtx,
			layout.Rigid(ui.strong(label, 13, ui.theme.Fg)),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(8)}.Layout(gtx, fields...)
			}))
	}
}

func (ui *nativeUI) optionGroup(title string, options []formOption, selected string, buttons []widget.Clickable) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		var items []layout.FlexChild
		for i, item := range options {
			items = append(items, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				button := &buttons[i]
				return button.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					pointer.CursorPointer.Add(gtx.Ops)
					semantic.RadioButton.Add(gtx.Ops)
					semantic.LabelOp(item.title).Add(gtx.Ops)
					semantic.SelectedOp(item.value == selected).Add(gtx.Ops)
					fg, bg, edge := ui.muted, ui.bar, ui.line
					if button.Hovered() {
						fg, bg = ui.theme.Fg, ui.hover
					}
					var label layout.Widget
					if item.value == selected {
						fg, bg, edge = ui.green, ui.selectedFill, rgb(0x487859)
						label = row(6, glyph(ui.icons.done, 15, fg), ui.strong(item.title, 13, fg))
					} else {
						label = ui.label(item.title, 13, fg)
					}
					if gtx.Focused(button) {
						edge = ui.blue
					}
					return surface(gtx, bg, edge, 6, padded(6, 8, align(layout.Center, label)))
				})
			}))
		}
		return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(5)}.Layout(gtx,
			layout.Rigid(ui.strong(title, 13, ui.theme.Fg)),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Gap: gtx.Dp(7)}.Layout(gtx, items...)
			}))
	}
}
