package desktop

import (
	"bytes"
	"image"
	"image/color"
	_ "image/png"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"
)

type nativeStyle struct {
	theme                                  *material.Theme
	surface, bar, line, rule, muted, track color.NRGBA
	green, blue, orange, red               color.NRGBA
	selectedFill, activeFill, nextFill, hover color.NRGBA
	agyIcon                                   paint.ImageOp
	icons                                     struct {
		refresh, usage, swap, cloud, arrow, people                                                *widget.Icon
		add, folder, down, key, edit, activate, power, hold, restore, remove, back, done, forward *widget.Icon
		info, search, close, star, unstar                                                         *widget.Icon
	}
}

func rgb(hex uint32) color.NRGBA {
	return color.NRGBA{R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex), A: 255}
}

func newNativeStyle() nativeStyle {
	s := nativeStyle{
		theme:   material.NewTheme(),
		surface: rgb(0x181a1c), bar: rgb(0x212427), line: rgb(0x404449), rule: rgb(0x313438),
		track: rgb(0x40464b), muted: rgb(0xadb5bf), green: rgb(0x80e79d), blue: rgb(0x9ab8ff),
		orange: rgb(0xf2ba73), red: rgb(0xff9292),
		selectedFill: rgb(0x24282d), activeFill: rgb(0x182b20), nextFill: rgb(0x182336), hover: rgb(0x292d31),
	}
	s.theme.Face = "Segoe UI, sans-serif"
	s.theme.Palette = material.Palette{Bg: rgb(0x101113), Fg: rgb(0xf3f5f7), ContrastBg: s.green, ContrastFg: rgb(0x102318)}
	s.icons.refresh = mustIcon(icons.NavigationRefresh)
	s.icons.usage = mustIcon(icons.DeviceDataUsage)
	s.icons.swap = mustIcon(icons.ActionSwapHoriz)
	s.icons.add = mustIcon(icons.SocialPersonAdd)
	s.icons.folder = mustIcon(icons.FileFolderOpen)
	s.icons.down = mustIcon(icons.NavigationExpandMore)
	s.icons.key = mustIcon(icons.CommunicationVPNKey)
	s.icons.edit = mustIcon(icons.EditorModeEdit)
	s.icons.activate = mustIcon(icons.ActionCheckCircle)
	s.icons.power = mustIcon(icons.ActionPowerSettingsNew)
	s.icons.hold = mustIcon(icons.DeviceAccessTime)
	s.icons.restore = mustIcon(icons.ActionRestore)
	s.icons.remove = mustIcon(icons.ActionDelete)
	s.icons.back = mustIcon(icons.NavigationArrowBack)
	s.icons.done = mustIcon(icons.ActionDone)
	s.icons.forward = mustIcon(icons.NavigationChevronRight)
	s.icons.cloud = mustIcon(icons.FileCloudQueue)
	s.icons.arrow = mustIcon(icons.NavigationArrowForward)
	s.icons.people = mustIcon(icons.SocialGroup)
	s.icons.info = mustIcon(icons.ActionInfoOutline)
	s.icons.search = mustIcon(icons.ActionSearch)
	s.icons.close = mustIcon(icons.NavigationClose)
	s.icons.star = mustIcon(icons.ToggleStar)
	s.icons.unstar = mustIcon(icons.ToggleStarBorder)
	s.agyIcon = loadEmbeddedPNG("assets/antigravity.png")
	return s
}

func loadEmbeddedPNG(path string) paint.ImageOp {
	raw, err := assets.ReadFile(path)
	if err != nil {
		panic(err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		panic(err)
	}
	return paint.NewImageOp(img)
}

func mustIcon(data []byte) *widget.Icon {
	icon, err := widget.NewIcon(data)
	if err != nil {
		panic(err)
	}
	return icon
}

func glyph(icon *widget.Icon, size unit.Dp, c color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		width := min(gtx.Dp(size), gtx.Constraints.Max.X, gtx.Constraints.Max.Y)
		if width <= 0 {
			return layout.Dimensions{}
		}
		gtx.Constraints = layout.Exact(image.Pt(width, width))
		return icon.Layout(gtx, c)
	}
}

// Draw the two paths from assets/mark.svg directly at the display scale.
func (s *nativeStyle) mark(gtx layout.Context) layout.Dimensions {
	side := gtx.Dp(28)
	size := image.Pt(side, side)
	fillRect(gtx, image.Rectangle{Max: size}, gtx.Dp(8), s.green)
	scale := float32(side) / 40
	path := func(c color.NRGBA, coords ...int) {
		var p clip.Path
		p.Begin(gtx.Ops)
		for i := 0; i < len(coords); i += 2 {
			pt := f32.Pt(float32(coords[i])*scale, float32(coords[i+1])*scale)
			if i == 0 {
				p.MoveTo(pt)
			} else {
				p.LineTo(pt)
			}
		}
		p.Close()
		paint.FillShape(gtx.Ops, c, clip.Outline{Path: p.End()}.Op())
	}
	path(s.theme.ContrastFg, 9, 9, 32, 9, 17, 25, 9, 25, 19, 15, 9, 15)
	path(rgb(0x1c5332), 31, 31, 8, 31, 23, 15, 31, 15, 21, 25, 31, 25)
	return layout.Dimensions{Size: size}
}

func (s *nativeStyle) providerIcon(provider string) layout.Widget {
	if provider != "antigravity" {
		return glyph(s.icons.cloud, 18, s.theme.Fg)
	}
	return func(gtx layout.Context) layout.Dimensions {
		side := gtx.Dp(18)
		gtx.Constraints = layout.Exact(image.Pt(side, side))
		return widget.Image{Src: s.agyIcon, Fit: widget.Contain}.Layout(gtx)
	}
}

func padded(x, y unit.Dp, child layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: x, Right: x, Top: y, Bottom: y}.Layout(gtx, child)
	}
}

func align(d layout.Direction, child layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions { return d.Layout(gtx, child) }
}

func row(gap unit.Dp, items ...layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, len(items))
		for i, item := range items {
			children[i] = layout.Rigid(item)
		}
		return layout.Flex{Gap: gtx.Dp(gap), Alignment: layout.Middle}.Layout(gtx, children...)
	}
}

func fillRect(gtx layout.Context, bounds image.Rectangle, radius int, c color.NRGBA) {
	if bounds.Empty() {
		return
	}
	radius = min(radius, bounds.Dx()/2, bounds.Dy()/2)
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(bounds, radius).Op(gtx.Ops))
}

func surface(gtx layout.Context, bg, edge color.NRGBA, radius unit.Dp, child layout.Widget) layout.Dimensions {
	return layout.Background{}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		size := gtx.Constraints.Min
		rect := image.Rectangle{Max: size}
		r := gtx.Dp(radius)
		if edge != bg {
			stroke := max(1, gtx.Dp(1))
			fillRect(gtx, rect, r, edge)
			rect = rect.Inset(stroke)
			r = max(0, r-stroke)
		}
		fillRect(gtx, rect, r, bg)
		return layout.Dimensions{Size: size}
	}, child)
}

func (s *nativeStyle) strip(gtx layout.Context, bg, rule color.NRGBA, child layout.Widget) layout.Dimensions {
	return layout.Background{}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		size := gtx.Constraints.Min
		fillRect(gtx, image.Rectangle{Max: size}, 0, bg)
		fillRect(gtx, image.Rect(0, size.Y-1, size.X, size.Y), 0, rule)
		return layout.Dimensions{Size: size}
	}, child)
}

func (s *nativeStyle) dot(c color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		n := gtx.Dp(7)
		size := image.Pt(n, n)
		paint.FillShape(gtx.Ops, c, clip.Ellipse{Max: size}.Op(gtx.Ops))
		return layout.Dimensions{Size: size}
	}
}

func (s *nativeStyle) text(value string, size unit.Sp, c color.NRGBA, weight font.Weight) layout.Widget {
	label := material.Label(s.theme, size, value)
	label.Font.Weight = weight
	label.Color = c
	label.MaxLines = 1
	label.Truncator = "…"
	return label.Layout
}

func (s *nativeStyle) label(value string, size unit.Sp, c color.NRGBA) layout.Widget {
	return s.text(value, size, c, font.Normal)
}

func (s *nativeStyle) strong(value string, size unit.Sp, c color.NRGBA) layout.Widget {
	return s.text(value, size, c, font.SemiBold)
}

func (s *nativeStyle) badge(value string, fg, bg color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return surface(gtx, bg, bg, 5, padded(7, 2, s.strong(value, 12, fg)))
	}
}

func (s *nativeStyle) button(click *widget.Clickable, icon *widget.Icon, title string, primary, enabled bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		content := func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp(title).Add(gtx.Ops)
			fg, bg, edge := s.theme.Fg, s.bar, rgb(0x51575e)
			switch {
			case !enabled:
				fg, bg, edge = rgb(0x8f959c), s.surface, s.rule
			case primary:
				fg, bg = s.theme.ContrastFg, s.green
				if click.Hovered() {
					bg = rgb(0xa2f5ba)
				}
				if click.Pressed() {
					bg = rgb(0x67cc89)
				}
				edge = bg
			case click.Pressed():
				bg = s.surface
			case click.Hovered():
				bg, edge = s.hover, s.muted
			}
			if enabled {
				pointer.CursorPointer.Add(gtx.Ops)
				if gtx.Focused(click) {
					edge = s.blue
				}
			}
			label := s.strong(title, 13, fg)
			if icon != nil {
				label = row(7, glyph(icon, 16, fg), label)
			}
			return surface(gtx, bg, edge, 6, padded(12, 7, label))
		}
		if !enabled {
			// Disabled controls must not subscribe to a press that could end
			// after a refresh has enabled a different action.
			ops := op.Record(gtx.Ops)
			dims := content(gtx.Disabled())
			draw := ops.Stop()
			defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
			semantic.EnabledOp(false).Add(gtx.Ops)
			draw.Add(gtx.Ops)
			return dims
		}
		return click.Layout(gtx, content)
	}
}
