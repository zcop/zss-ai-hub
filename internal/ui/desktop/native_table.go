package desktop

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

func (ui *nativeUI) table(gtx layout.Context) layout.Dimensions {
	return surface(gtx, ui.surface, ui.line, 9, padded(1, 1, func(gtx layout.Context) layout.Dimensions {
		defer clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Max}, gtx.Dp(8)).Push(gtx.Ops).Pop()
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return ui.strip(gtx, ui.bar, ui.line, padded(14, 9, func(gtx layout.Context) layout.Dimensions {
					return ui.columns(gtx, nil)
				}))
			}),
			layout.Flexed(1, ui.profileList),
			layout.Rigid(ui.detailsPanel),
		)
	}))
}

func (ui *nativeUI) profileList(gtx layout.Context) layout.Dimensions {
	if len(ui.data.Accounts) == 0 {
		return ui.empty(gtx)
	}
	if len(ui.visible) == 0 {
		return layout.Center.Layout(gtx, ui.label("No matching profiles. Clear the search to see all profiles.", 14, ui.muted))
	}
	style := material.List(ui.theme, &ui.list)
	// Leave the header and rows the same width even when the scrollbar appears.
	style.AnchorStrategy = material.Overlay
	style.Indicator.MinorWidth = 5
	style.Indicator.Color = ui.muted
	return style.Layout(gtx, len(ui.visible), func(gtx layout.Context, index int) layout.Dimensions {
		p := ui.visible[index]
		key := p.ref()
		button := ui.rows[key]
		if button == nil {
			button = new(widget.Clickable)
			ui.rows[key] = button
		}
		// Subscribe as soon as the row is drawn. The primary click gesture
		// uses its own tag, so this also works for newly visible rows.
		gtx.Event(pointer.Filter{Target: button, Kinds: pointer.Press})
		return button.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			semantic.LabelOp(nativeTitle(p.Provider) + " / " + p.Name).Add(gtx.Ops)
			if p.Priority {
				semantic.DescriptionOp("Priority").Add(gtx.Ops)
			}
			bg := ui.surface
			selected := ui.selected == p.ref()
			highlighted := button.Hovered() || gtx.Focused(button)
			switch {
			case p.Active && selected:
				bg = rgb(0x1f392a)
			case p.Active && highlighted:
				bg = rgb(0x1c3225)
			case p.Active:
				bg = ui.activeFill
			case p.Next && selected:
				bg = rgb(0x1f2f49)
			case p.Next && highlighted:
				bg = rgb(0x1c2a40)
			case p.Next:
				bg = ui.nextFill
			case selected:
				bg = ui.selectedFill
			case highlighted:
				bg = ui.hover
			}
			dims := ui.strip(gtx, bg, ui.rule, padded(14, 9, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = gtx.Dp(21)
				return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.Y = 0
					return ui.columns(gtx, p)
				})
			}))
			if selected || gtx.Focused(button) {
				accent := ui.muted
				switch {
				case p.Active:
					accent = ui.green
				case p.Next || gtx.Focused(button):
					accent = ui.blue
				}
				fillRect(gtx, image.Rect(0, 0, gtx.Dp(3), dims.Size.Y-1), 0, accent)
			}
			return dims
		})
	})
}

// The same column definition drives both the header and every account.
// Keep health and both balances visible even at the minimum window width.
func (ui *nativeUI) columns(gtx layout.Context, p *nativeAccount) layout.Dimensions {
	header := p == nil
	if header {
		p = &nativeAccount{}
	}
	compact := gtx.Constraints.Max.X < gtx.Dp(900)
	short, weekly := p.readings()
	hideQuota := !p.showQuotaValues()
	cell := func(weight float32, title string, d layout.Direction, w layout.Widget) layout.FlexChild {
		if header {
			w = ui.strong(title, 12, ui.muted)
		}
		return layout.Flexed(weight, align(d, w))
	}
	provider := ui.providerIcon(p.Provider)
	if !compact {
		provider = row(7, provider, ui.label(nativeTitle(p.Provider), 13, ui.muted))
	}
	nameColor := ui.theme.Fg
	if !p.Enabled {
		nameColor = ui.muted
	}
	name := func(gtx layout.Context) layout.Dimensions {
		var parts []layout.FlexChild
		if compact {
			parts = append(parts, layout.Rigid(provider))
		}
		if p.Priority {
			parts = append(parts, layout.Rigid(glyph(ui.icons.star, 15, ui.orange)))
		}
		parts = append(parts, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = 0
			return ui.strong(p.Name, 14, nameColor)(gtx)
		}))
		if p.Next {
			parts = append(parts, layout.Rigid(ui.badge("Next", ui.blue, rgb(0x253247))))
		}
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(5)}.Layout(gtx, parts...)
	}
	health := p.healthLabel(gtx.Now)
	if p.Provider == "antigravity" && p.Enabled {
		switch health {
		case "Google verification required":
			health = "Verify account"
		case "AGY CLI unavailable":
			health = "CLI unavailable"
		case "Model at capacity":
			health = "At capacity"
		case "Request timed out":
			health = "Timed out"
		}
	}
	tone := ui.healthTone(*p, health)
	columns := []layout.FlexChild{cell(1.65, "Name", layout.W, name)}
	if !compact {
		columns = append(columns, cell(1.22, "Provider", layout.W, provider))
	}
	columns = append(columns,
		cell(1.21, "Health", layout.W, row(7, ui.dot(tone), ui.label(health, 13, tone))),
		cell(1.2, "5h left", layout.Center, ui.meter(short, ui.green, hideQuota)),
		cell(1.2, "Weekly left", layout.Center, ui.meter(weekly, ui.blue, hideQuota)),
	)
	if !compact {
		columns = append(columns, cell(.78, "Checked", layout.Center, ui.label(p.checked(gtx.Now), 13, ui.muted)))
	}
	quotaNow := gtx.Now.Add(time.Duration(p.QuotaOffsetSeconds) * time.Second)
	columns = append(columns, cell(1.85, "5h / weekly reset", layout.Center, ui.resets(quotaNow, short, weekly)))
	if gtx.Constraints.Max.X >= gtx.Dp(1050) {
		columns = append(columns, cell(.68, "Refills", layout.Center, ui.label(refills(p), 13, ui.theme.Fg)))
	}
	return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx, columns...)
}

func (ui *nativeUI) healthTone(p nativeAccount, label string) color.NRGBA {
	switch {
	case !p.Enabled:
		return ui.muted
	case label == "Ready":
		return ui.green
	case label == "Cooldown" || label == "On hold" || label == "Stale" || label == "Refresh needed":
		return ui.orange
	case label == "Depleted" || p.problem():
		return ui.red
	}
	return ui.muted
}

func (ui *nativeUI) meter(w nativeWindow, accent color.NRGBA, cached bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		value := w.percent()
		if cached {
			return ui.label("Cached", 12, ui.muted)(gtx)
		}
		if value == "—" {
			return ui.label(value, 13, ui.muted)(gtx)
		}
		n := *w.RemainingPercent
		fg := ui.theme.Fg
		switch {
		case n == 0:
			fg = ui.red
		case n <= 10:
			fg, accent = ui.orange, ui.orange
		}
		track := func(gtx layout.Context) layout.Dimensions {
			size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(5))
			bounds := image.Rectangle{Max: size}
			fillRect(gtx, bounds, size.Y/2, ui.track)
			if n > 0 {
				bounds.Max.X = max(1, int(math.Round(float64(size.X)*n/100)))
				fillRect(gtx, bounds, size.Y/2, accent)
			}
			return layout.Dimensions{Size: size}
		}
		number := func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = min(gtx.Dp(43), gtx.Constraints.Max.X)
			return layout.W.Layout(gtx, row(1, ui.strong(value[:len(value)-1], 13, fg), ui.label("%", 12, ui.muted)))
		}
		if gtx.Constraints.Max.X < gtx.Dp(72) {
			return ui.strong(value, 13, fg)(gtx)
		}
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(5)}.Layout(gtx, layout.Flexed(1, track), layout.Rigid(number))
	}
}

func (ui *nativeUI) resets(now time.Time, short, weekly nativeWindow) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		timeCell := func(w nativeWindow) layout.FlexChild {
			v := w.reset(now)
			c := ui.theme.Fg
			if v == "—" {
				c = ui.muted
			}
			if v == "Due" {
				c = ui.orange
			}
			return layout.Flexed(1, align(layout.Center, ui.label(v, 13, c)))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			timeCell(short),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				size := image.Pt(1, gtx.Dp(13))
				fillRect(gtx, image.Rectangle{Max: size}, 0, ui.line)
				return layout.Dimensions{Size: size}
			}),
			timeCell(weekly))
	}
}

func refills(p *nativeAccount) string {
	if p.showQuotaValues() && p.Quota != nil && p.Quota.ResetCredits != nil {
		return fmt.Sprint(*p.Quota.ResetCredits)
	}
	return "—"
}

func (ui *nativeUI) detailsPanel(gtx layout.Context) layout.Dimensions {
	p := ui.selectedAccount()
	if p == nil {
		return layout.Dimensions{}
	}
	next := ui.data.nextFor(p.Provider)
	available := ui.busy == ""
	dims := surface(gtx, ui.bar, ui.bar, 0, padded(14, 11, func(gtx layout.Context) layout.Dimensions {
		detail := nativeTitle(p.Provider) + "   ·   " + p.roleLabel() + "   ·   " + p.healthLabel(gtx.Now)
		if p.QueuePosition > 0 {
			detail += fmt.Sprintf("   ·   Queue #%d", p.QueuePosition)
			if p.Live != nil && ui.data.MonitorStatus == "running" && p.Live.NextCheckAt.After(gtx.Now) {
				detail += "   ·   Check in " + nativeDuration(p.Live.NextCheckAt.Sub(gtx.Now))
			}
		}
		if p.Quota != nil && p.Quota.Plan != "" {
			detail += "   ·   " + nativeTitle(p.Quota.Plan)
		}
		if gtx.Constraints.Max.X < gtx.Dp(900) {
			detail += "   ·   Checked " + p.checked(gtx.Now)
		}
		if gtx.Constraints.Max.X < gtx.Dp(1050) {
			detail += "   ·   Refills " + refills(p)
		}
		hint := ""
		if p.Provider == "codex" && !ui.data.SwitchSupported {
			hint = "Codex switching unavailable"
		} else if next == nil {
			hint = "No standby available"
		}
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(10)}.Layout(gtx,
			layout.Rigid(ui.providerIcon(p.Provider)),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(2)}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(8)}.Layout(gtx,
							layout.Flexed(1, ui.strong(p.Name, 15, ui.theme.Fg)),
							layout.Rigid(ui.label(hint, 12, ui.muted)))
					}),
					layout.Rigid(ui.label(detail, 12, ui.muted)),
				)
			}),
			layout.Rigid(ui.button(&ui.check, ui.icons.usage, "Sync usage", false, available && p.Enabled)),
			layout.Rigid(ui.button(&ui.next, ui.icons.swap, "Switch to next", true, available && next != nil)),
		)
	}))
	fillRect(gtx, image.Rect(0, 0, dims.Size.X, 1), 0, ui.line)
	return dims
}
