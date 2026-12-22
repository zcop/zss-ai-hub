package desktop

import (
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

type nativeProxyManager struct {
	data     nativeProxySnapshot
	tab      int
	selected int
	rows     []widget.Clickable
	profiles []widget.Clickable
	list     widget.List
	close    widget.Clickable
	refresh  widget.Clickable
	check    widget.Clickable
	checkAll widget.Clickable
	toggle   widget.Clickable
	enable   widget.Clickable
	disable  widget.Clickable
	tabs     [4]widget.Clickable
}

func newNativeProxyManager() *nativeProxyManager {
	p := &nativeProxyManager{}
	p.list.Axis = layout.Vertical
	return p
}

func (ui *nativeUI) openProxyManager() {
	if ui.busy != "" {
		return
	}
	ui.proxy = newNativeProxyManager()
	ui.start(action{Action: "proxy-overview"})
}

func (ui *nativeUI) proxyInput(gtx layout.Context) {
	p := ui.proxy
	if p == nil {
		return
	}
	if p.close.Clicked(gtx) || pressed(gtx, key.NameEscape, 0) {
		ui.proxy = nil
		ui.poll = nil
		ui.nextPoll = gtx.Now
		ui.err = ""
		return
	}
	if ui.busy != "" {
		return
	}
	for i := range p.tabs {
		if p.tabs[i].Clicked(gtx) {
			p.tab = i
			p.selected = 0
			p.list.Position = layout.Position{}
			return
		}
	}
	rows := p.rows
	if p.tab == 1 {
		rows = p.profiles
	}
	for i := range rows {
		if rows[i].Clicked(gtx) {
			p.selected = i
			return
		}
	}
	if p.refresh.Clicked(gtx) || pressed(gtx, "R", 0) {
		ui.start(action{Action: "proxy-overview"})
		return
	}
	if p.tab == 2 {
		if p.check.Clicked(gtx) || pressed(gtx, "C", 0) {
			if endpoint := p.selectedEndpoint(); endpoint != nil {
				ui.start(action{Action: "proxy-check", Name: endpoint.Name})
			}
			return
		}
		if p.checkAll.Clicked(gtx) || pressed(gtx, "A", 0) {
			ui.start(action{Action: "proxy-check-all"})
			return
		}
	}
	if p.tab == 0 {
		if endpoint := p.selectedEndpoint(); endpoint != nil {
			if endpoint.Enabled && (p.disable.Clicked(gtx) || pressed(gtx, "D", 0)) {
				ui.start(action{Action: "proxy-disable", Name: endpoint.Name})
				return
			}
			if !endpoint.Enabled && (p.enable.Clicked(gtx) || pressed(gtx, "E", 0)) {
				ui.start(action{Action: "proxy-enable", Name: endpoint.Name})
				return
			}
		}
	}
	if p.tab == 3 && (p.toggle.Clicked(gtx) || pressed(gtx, "K", 0)) {
		fallback := "direct"
		if p.data.Policy.ProxyFallback == "direct" {
			fallback = "kill-switch"
		}
		ui.start(action{Action: "proxy-fallback", ProxyFallback: fallback})
	}
}

// A concurrent edit may insert or remove rows before the selection.
func (p *nativeProxyManager) replace(data nativeProxySnapshot) {
	if p.tab == 1 {
		if p.selected >= 0 && p.selected < len(p.data.Profiles) {
			id := p.data.Profiles[p.selected].ID
			for i, profile := range data.Profiles {
				if id != "" && profile.ID == id {
					p.selected = i
					break
				}
			}
		}
	} else if previous := p.selectedEndpoint(); previous != nil {
		for i, endpoint := range data.Endpoints {
			if endpoint.Name == previous.Name {
				p.selected = i
				break
			}
		}
	}
	p.data = data
	p.syncRows()
}

func (p *nativeProxyManager) selectedEndpoint() *nativeProxyEndpoint {
	if p.selected < 0 || p.selected >= len(p.data.Endpoints) {
		return nil
	}
	return &p.data.Endpoints[p.selected]
}

func (p *nativeProxyManager) syncRows() {
	if len(p.rows) != len(p.data.Endpoints) {
		p.rows = make([]widget.Clickable, len(p.data.Endpoints))
	}
	if len(p.profiles) != len(p.data.Profiles) {
		p.profiles = make([]widget.Clickable, len(p.data.Profiles))
	}
	count := len(p.data.Endpoints)
	if p.tab == 1 {
		count = len(p.data.Profiles)
	}
	p.selected = max(0, min(p.selected, count-1))
}

func (ui *nativeUI) proxyScreen(gtx layout.Context) layout.Dimensions {
	p := ui.proxy
	p.syncRows()
	return surface(gtx, ui.surface, ui.line, 10, padded(18, 14, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(12)}.Layout(gtx,
			layout.Rigid(ui.proxyScreenHeader),
			layout.Rigid(ui.proxyTabs),
			layout.Rigid(ui.proxySummary),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if ui.err == "" {
					return layout.Dimensions{}
				}
				return ui.label(ui.err, 13, ui.red)(gtx)
			}),
			layout.Flexed(1, ui.proxyTabContent),
			layout.Rigid(ui.proxyActions),
		)
	}))
}

func (ui *nativeUI) proxyScreenHeader(gtx layout.Context) layout.Dimensions {
	return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(10)}.Layout(gtx,
		layout.Rigid(ui.strong("Proxy Manager", 22, ui.theme.Fg)),
		layout.Flexed(1, align(layout.E, ui.label("Outbound routes for ZAI", 13, ui.muted))),
		layout.Rigid(ui.iconButton(&ui.proxy.close, ui.icons.close, "Close")),
	)
}

func (ui *nativeUI) proxyTabs(gtx layout.Context) layout.Dimensions {
	p := ui.proxy
	var children []layout.FlexChild
	labels := []string{"Overview", "Routes", "Health", "Policy"}
	for i, label := range labels {
		i, label := i, label
		children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			button := &p.tabs[i]
			return button.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				fg, bg, edge := ui.muted, ui.bar, ui.line
				if p.tab == i {
					fg, bg, edge = ui.green, ui.selectedFill, rgb(0x487859)
				} else if button.Hovered() || gtx.Focused(button) {
					fg, bg, edge = ui.theme.Fg, ui.hover, ui.blue
				}
				pointer.CursorPointer.Add(gtx.Ops)
				semantic.Button.Add(gtx.Ops)
				semantic.LabelOp(label).Add(gtx.Ops)
				return surface(gtx, bg, edge, 6, padded(8, 8, align(layout.Center, ui.strong(label, 13, fg))))
			})
		}))
	}
	return layout.Flex{Gap: gtx.Dp(8)}.Layout(gtx, children...)
}

func (ui *nativeUI) proxySummary(gtx layout.Context) layout.Dimensions {
	p := ui.proxy
	ready, cooldown, disabled := 0, 0, 0
	for _, endpoint := range p.data.Endpoints {
		switch endpoint.Status {
		case "ready":
			ready++
		case "cooldown":
			cooldown++
		case "disabled":
			disabled++
		}
	}
	fallback := p.data.Policy.ProxyFallback
	if fallback == "" {
		fallback = "kill-switch"
	}
	return surface(gtx, ui.bar, ui.bar, 7, padded(13, 9, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(20)}.Layout(gtx,
			layout.Rigid(ui.strong("Endpoints", 14, ui.theme.Fg)),
			layout.Rigid(ui.badge("ready "+itoa(ready), ui.green, rgb(0x23432e))),
			layout.Rigid(ui.badge("cooldown "+itoa(cooldown), ui.orange, rgb(0x473622))),
			layout.Rigid(ui.badge("disabled "+itoa(disabled), ui.muted, ui.surface)),
			layout.Flexed(1, align(layout.E, ui.label("Fallback: "+fallback, 13, ui.muted))),
		)
	}))
}

func itoa(value int) string {
	if value < 0 {
		return "0"
	}
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for value > 0 {
		i--
		digits[i] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[i:])
}

func (ui *nativeUI) proxyTabContent(gtx layout.Context) layout.Dimensions {
	switch ui.proxy.tab {
	case 1:
		return ui.proxyRoutes(gtx)
	case 2:
		return ui.proxyHealth(gtx)
	case 3:
		return ui.proxyPolicy(gtx)
	default:
		return ui.proxyOverview(gtx)
	}
}

func (ui *nativeUI) proxyOverview(gtx layout.Context) layout.Dimensions {
	return ui.proxyEndpointTable(gtx, false)
}

func (ui *nativeUI) proxyHealth(gtx layout.Context) layout.Dimensions {
	return ui.proxyEndpointTable(gtx, true)
}

func (ui *nativeUI) proxyEndpointTable(gtx layout.Context, health bool) layout.Dimensions {
	p := ui.proxy
	style := material.List(ui.theme, &p.list)
	style.AnchorStrategy = material.Overlay
	style.Indicator.MinorWidth = 5
	return style.Layout(gtx, len(p.data.Endpoints), func(gtx layout.Context, index int) layout.Dimensions {
		e := p.data.Endpoints[index]
		button := &p.rows[index]
		return button.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			selected := index == p.selected
			bg := ui.surface
			if selected {
				bg = ui.selectedFill
			} else if button.Hovered() || gtx.Focused(button) {
				bg = ui.hover
			}
			state := e.Status
			tone := ui.muted
			if state == "ready" {
				tone = ui.green
			} else if state == "cooldown" {
				tone = ui.orange
			} else if state == "disabled" {
				state = "disabled"
			}
			if health {
				state = state + "   " + e.URL
			}
			return ui.strip(gtx, bg, ui.rule, padded(13, 10, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(12)}.Layout(gtx,
					layout.Rigid(glyph(ui.icons.key, 17, tone)),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(3)}.Layout(gtx,
							layout.Rigid(ui.strong(e.Name, 14, ui.theme.Fg)),
							layout.Rigid(ui.label(e.URL, 12, ui.muted)),
						)
					}),
					layout.Rigid(ui.label(e.Pool+"  "+state, 13, tone)),
					layout.Rigid(ui.label(itoa(e.Members)+"/"+itoa(e.Seats), 13, ui.muted)),
				)
			}))
		})
	})
}

func (ui *nativeUI) proxyRoutes(gtx layout.Context) layout.Dimensions {
	p := ui.proxy
	style := material.List(ui.theme, &p.list)
	style.AnchorStrategy = material.Overlay
	style.Indicator.MinorWidth = 5
	return style.Layout(gtx, len(p.data.Profiles), func(gtx layout.Context, index int) layout.Dimensions {
		profile := p.data.Profiles[index]
		button := &p.profiles[index]
		return button.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			bg := ui.surface
			if index == p.selected {
				bg = ui.selectedFill
			} else if button.Hovered() || gtx.Focused(button) {
				bg = ui.hover
			}
			route := profile.Proxy
			proxy := route
			if proxy == "" {
				proxy = "Direct"
			}
			state := "assigned"
			if profile.Mode == "auto-fill" && route == "" {
				state = "queued"
			} else if !profile.Available && profile.DirectFallback {
				state = "direct fallback"
			} else if !profile.Available {
				state = "unavailable"
			}
			return ui.strip(gtx, bg, ui.rule, padded(13, 10, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(14)}.Layout(gtx,
					layout.Flexed(1, ui.strong(profile.Profile, 14, ui.theme.Fg)),
					layout.Rigid(ui.label(profile.Mode, 13, ui.muted)),
					layout.Rigid(ui.label(proxy, 13, ui.theme.Fg)),
					layout.Rigid(ui.label(state, 13, ui.muted)),
				)
			}))
		})
	})
}

func (ui *nativeUI) proxyPolicy(gtx layout.Context) layout.Dimensions {
	p := ui.proxy
	fallback := p.data.Policy.ProxyFallback
	if fallback == "" {
		fallback = "kill-switch"
	}
	return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(13)}.Layout(gtx,
		layout.Rigid(ui.strong("Routing policy", 16, ui.theme.Fg)),
		layout.Rigid(ui.label("Proxy failover   "+p.data.Policy.ProxyFailover, 14, ui.muted)),
		layout.Rigid(ui.label("Proxy fallback   "+fallback, 14, ui.theme.Fg)),
		layout.Rigid(ui.label("Kill-switch blocks a request when its assigned proxy is unavailable.", 13, ui.muted)),
		layout.Rigid(ui.label("Direct fallback permits local networking after proxy failure.", 13, ui.muted)),
	)
}

func (ui *nativeUI) proxyActions(gtx layout.Context) layout.Dimensions {
	p := ui.proxy
	var items []layout.FlexChild
	if p.tab == 2 {
		items = append(items,
			layout.Rigid(ui.button(&p.check, ui.icons.usage, "Check selected", true, ui.busy == "" && len(p.data.Endpoints) > 0)),
			layout.Rigid(ui.button(&p.checkAll, ui.icons.refresh, "Check all", false, ui.busy == "" && len(p.data.Endpoints) > 0)),
		)
	}
	if p.tab == 0 {
		if endpoint := p.selectedEndpoint(); endpoint != nil {
			if endpoint.Enabled {
				items = append(items, layout.Rigid(ui.button(&p.disable, ui.icons.power, "Disable selected", false, ui.busy == "")))
			} else {
				items = append(items, layout.Rigid(ui.button(&p.enable, ui.icons.activate, "Enable selected", true, ui.busy == "")))
			}
		}
	}
	if p.tab == 3 {
		items = append(items, layout.Rigid(ui.button(&p.toggle, ui.icons.power, "Toggle fallback", true, ui.busy == "")))
	}
	items = append(items,
		layout.Flexed(1, align(layout.E, ui.label("R refresh   Esc close", 12, ui.muted))),
		layout.Rigid(ui.button(&p.refresh, ui.icons.refresh, "Refresh", false, ui.busy == "")),
	)
	return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(9)}.Layout(gtx, items...)
}
