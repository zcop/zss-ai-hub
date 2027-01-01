package desktop

import (
	"fmt"
	"image"
	"image/color"

	"gioui.org/layout"
)

func (ui *nativeUI) providers(gtx layout.Context) layout.Dimensions {
	var children []layout.FlexChild
	for _, summary := range ui.data.summaries() {
		children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return surface(gtx, ui.surface, ui.line, 9, padded(15, 11, ui.providerCard(summary)))
		}))
	}
	return layout.Flex{Gap: gtx.Dp(12)}.Layout(gtx, children...)
}

func (ui *nativeUI) providerCard(p providerSummary) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		title := row(8, ui.providerIcon(p.provider), ui.strong(nativeTitle(p.provider), 15, ui.theme.Fg))
		counts := []layout.Widget{ui.label(fmt.Sprintf("%d standby", p.standby), 13, ui.muted)}
		if p.problems > 0 {
			noun := "errors"
			if p.problems == 1 {
				noun = "error"
			}
			counts = append(counts, ui.label(fmt.Sprintf("%d %s", p.problems, noun), 13, ui.red))
		}
		swatch := func(fill, border color.NRGBA, label string) layout.Widget {
			return row(5,
				func(gtx layout.Context) layout.Dimensions {
					size := image.Pt(gtx.Dp(12), gtx.Dp(12))
					bounds := image.Rectangle{Max: size}
					fillRect(gtx, bounds, gtx.Dp(3), border)
					fillRect(gtx, bounds.Inset(1), gtx.Dp(2), fill)
					return layout.Dimensions{Size: size}
				},
				ui.label(label, 12, ui.muted),
			)
		}
		legend := row(10,
			swatch(ui.activeFill, ui.green, "Active"),
			swatch(ui.nextFill, ui.blue, "Next"),
		)
		right := func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.End, Gap: gtx.Dp(4)}.Layout(gtx,
				layout.Rigid(row(12, counts...)),
				layout.Rigid(legend),
			)
		}
		header := func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Start, Gap: gtx.Dp(8)}.Layout(gtx,
				layout.Rigid(title), layout.Flexed(1, align(layout.E, right)))
		}
		member := func(label, name string, tone color.NRGBA) layout.Widget {
			if name == "None" {
				tone = ui.muted
			}
			return row(8, ui.label(label, 13, ui.muted), ui.strong(name, 14, tone))
		}
		rotation := func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx,
				layout.Flexed(1, member("Active", p.active, ui.green)),
				layout.Rigid(glyph(ui.icons.arrow, 16, ui.muted)),
				layout.Flexed(1, member("Next", p.next, ui.blue)),
			)
		}
		return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(9)}.Layout(gtx,
			layout.Rigid(header), layout.Rigid(rotation))
	}
}
