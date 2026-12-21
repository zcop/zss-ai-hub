package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/widget"
)

func (ui *nativeUI) readDashboard() (nativeWindowSnapshot, error) {
	var data nativeWindowSnapshot
	ctx, cancel := context.WithTimeout(ui.ctx, 12*time.Second)
	defer cancel()
	raw, err := ui.run(ctx, []string{"accounts", "--dashboard"})
	if err != nil {
		return data, err
	}
	if err := json.Unmarshal(raw, &data); err != nil || data.Accounts == nil {
		return data, errors.New("invalid dashboard response")
	}
	return data, nil
}

func (ui *nativeUI) readProxyManager() (nativeProxySnapshot, error) {
	var data nativeProxySnapshot
	ctx, cancel := context.WithTimeout(ui.ctx, 12*time.Second)
	defer cancel()
	raw, err := ui.run(ctx, []string{"proxy", "overview"})
	if err != nil {
		return data, err
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return data, errors.New("invalid proxy manager response")
	}
	return data, nil
}

type nativeUI struct {
	nativeStyle
	ctx                  context.Context
	run                  func(context.Context, []string) ([]byte, error)
	invalidate           func()
	data                 nativeWindowSnapshot
	result               chan dashboardUpdate
	busy, err            string
	selected             profileRef
	visible              []*nativeAccount
	filter               widget.Editor
	clearFilter          widget.Clickable
	rows                 map[profileRef]*widget.Clickable
	list                 widget.List
	refresh, next, check widget.Clickable
	proxyOpen            widget.Clickable
	accounts             accountControls
	proxy                *nativeProxyManager
	signIn               func(context.Context, []string) ([]byte, error)
}

type profileRef struct{ provider, id string }

type dashboardUpdate struct {
	data                 nativeWindowSnapshot
	proxy                *nativeProxySnapshot
	err                  error
	focus                profileRef
	accountAction, saved bool
}

func newNativeUI(ctx context.Context, cli string) *nativeUI {
	ui := &nativeUI{
		ctx: ctx, nativeStyle: newNativeStyle(),
		run:    func(ctx context.Context, args []string) ([]byte, error) { return command(ctx, cli, args) },
		rows:   make(map[profileRef]*widget.Clickable),
		result: make(chan dashboardUpdate, 1),
	}
	ui.list.Axis = layout.Vertical
	ui.filter.SingleLine = true
	ui.filter.Submit = true
	ui.filter.MaxLen = 128
	return ui
}

// CLI calls never block drawing. Only the window loop changes view state.
func (ui *nativeUI) start(a action) {
	if ui.busy != "" {
		return
	}
	args := a.arguments()
	if args == nil {
		ui.err = "This action is unavailable."
		return
	}
	ui.err = ""
	switch a.Action {
	case "snapshot":
		ui.busy = "Refreshing…"
	case "check":
		ui.busy = "Checking usage…"
	case "next":
		ui.busy = "Switching…"
	case "start-weekly":
		ui.busy = "Starting weekly windows…"
	case "proxy-overview":
		ui.busy = "Loading proxies…"
	case "proxy-check":
		ui.busy = "Checking proxy…"
	case "proxy-check-all":
		ui.busy = "Checking proxies…"
	case "proxy-enable", "proxy-disable":
		ui.busy = "Saving proxy settings…"
	case "proxy-fallback":
		ui.busy = "Saving proxy policy…"
	}
	go func() {
		var update dashboardUpdate
		if a.Action != "snapshot" {
			if _, err := ui.run(ui.ctx, args); err != nil {
				update.err = errors.New((accountRequest{kind: a.Action}).failure(err))
			} else if a.Action == "next" {
				update.focus = profileRef{a.Provider, a.ID}
			}
		}
		if ui.ctx.Err() != nil {
			ui.result <- update
			return
		}
		var err error
		proxyAction := a.Action == "proxy-overview" || a.Action == "proxy-check" || a.Action == "proxy-check-all" || a.Action == "proxy-fallback"
		if proxyAction {
			var proxyData nativeProxySnapshot
			proxyData, err = ui.readProxyManager()
			if err == nil {
				update.proxy = &proxyData
			}
		} else {
			update.data, err = ui.readDashboard()
		}
		if err != nil {
			update.err = errors.New("Could not read ZAI data. Check zai.exe and refresh.")
		}
		ui.sendUpdate(update)
	}()
}

func (ui *nativeUI) applyUpdate(update dashboardUpdate) {
	ui.busy, ui.err = "", ""
	if update.err != nil {
		ui.err = update.err.Error()
	}
	if update.accountAction {
		ui.finishAccount(update)
	}
	if update.proxy != nil {
		if ui.proxy != nil {
			ui.proxy.data = *update.proxy
			ui.proxy.err = ""
		}
		return
	}
	if update.data.Accounts == nil {
		return
	}
	ui.data = update.data
	if update.focus.id != "" {
		ui.selected = update.focus
		ui.filter.SetText("")
	}
	if len(ui.data.Accounts) == 0 {
		ui.filter.SetText("")
	}
	ui.filterProfiles()
	if update.focus.id != "" {
		for i, p := range ui.visible {
			if p.ref() == update.focus {
				ui.list.ScrollTo(i)
				break
			}
		}
	}
	// Keep interaction state only for profiles still in the catalog.
	rows := make(map[profileRef]*widget.Clickable, len(ui.rows))
	for _, p := range ui.data.Accounts {
		if button := ui.rows[p.ref()]; button != nil {
			rows[p.ref()] = button
		}
	}
	ui.rows = rows
}

func (p *nativeAccount) ref() profileRef { return profileRef{p.Provider, p.ID} }

func (ui *nativeUI) selectedAccount() *nativeAccount {
	for _, p := range ui.visible {
		if p.ref() == ui.selected {
			return p
		}
	}
	return nil
}

func (ui *nativeUI) handleClicks(gtx layout.Context) {
	if ui.proxy != nil {
		ui.proxyInput(gtx)
		return
	}
	if ui.accountInput(gtx) {
		return
	}
	if ui.busy == "" && (ui.proxyOpen.Clicked(gtx) || pressed(gtx, "P", 0)) {
		ui.openProxyManager()
		return
	}
	// Process actions against the snapshot that was visible when clicked.
	previous := ui.selected
	ui.updateFilter(gtx)
	ui.navigateRows(gtx)
	for id, button := range ui.rows {
		if button.Clicked(gtx) {
			ui.selected = id
			gtx.Execute(key.FocusCmd{})
		}
	}
	if ui.busy != "" || previous != ui.selected {
		ui.refresh.Clicked(gtx)
		ui.check.Clicked(gtx)
		ui.next.Clicked(gtx)
		return
	}
	if ui.refresh.Clicked(gtx) {
		ui.start(action{Action: "snapshot"})
	}
	if p := ui.selectedAccount(); p != nil {
		if ui.check.Clicked(gtx) && p.Enabled {
			ui.start(action{Action: "check", ID: p.ID, Provider: p.Provider})
		}
		if ui.next.Clicked(gtx) {
			// The CLI checks the expected candidate ID before it switches.
			if next := ui.data.nextFor(p.Provider); next != nil {
				ui.start(action{Action: "next", ID: next.ID, Provider: next.Provider})
			}
		}
	}
}

func (ui *nativeUI) frame(gtx layout.Context) {
	ui.handleClicks(gtx)
	select {
	case update := <-ui.result:
		ui.applyUpdate(update)
	default:
	}
	if ui.accounts.dialog != nil || ui.accounts.menu != nil {
		defer ui.accountOverlay(gtx)
		gtx = gtx.Disabled()
	}
	paint.Fill(gtx.Ops, ui.theme.Bg)
	// Age and reset labels are local. Redrawing never requests a live check.
	if len(ui.data.Accounts) > 0 {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Truncate(time.Minute).Add(time.Minute)})
	}
	content := ui.dashboard
	if ui.proxy != nil {
		content = ui.proxyScreen
	}
	layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(ui.header),
		layout.Flexed(1, padded(18, 14, content)),
	)
}

func (ui *nativeUI) dashboard(gtx layout.Context) layout.Dimensions {
	children := []layout.FlexChild{layout.Rigid(ui.toolbar)}
	if ui.err != "" {
		children = append(children, layout.Rigid(ui.label(ui.err, 13, ui.red)))
	}
	if len(ui.data.Accounts) > 0 {
		children = append(children, layout.Rigid(ui.providers))
	}
	children = append(children, layout.Flexed(1, ui.table))
	return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(12)}.Layout(gtx, children...)
}

func (ui *nativeUI) header(gtx layout.Context) layout.Dimensions {
	service := func(name, state string) layout.Widget {
		tone := ui.muted
		if state == "running" {
			tone = ui.green
		}
		if state == "error" {
			tone = ui.red
		}
		if state == "" {
			state = "unknown"
		}
		return row(7, ui.dot(tone), ui.label(name, 13, ui.muted), ui.label(state, 13, ui.theme.Fg))
	}
	return ui.strip(gtx, ui.surface, ui.line, padded(18, 10, func(gtx layout.Context) layout.Dimensions {
		traffic := ""
		if ui.data.RelayStatus == "running" && gtx.Constraints.Max.X >= gtx.Dp(900) {
			traffic = fmt.Sprintf("%d clients   %d requests", ui.data.RelayClients, ui.data.RelayRequests)
		}
		if ui.data.MonitorStatus == "unsupported" && ui.data.RelayStatus == "unsupported" {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(ui.brand),
				layout.Flexed(1, align(layout.E, row(7, glyph(ui.icons.info, 16, ui.muted), ui.label("Monitor and relay are unavailable on Windows", 13, ui.muted)))),
			)
		}
		return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(22)}.Layout(gtx,
			layout.Rigid(ui.brand),
			layout.Flexed(1, align(layout.E, ui.label(traffic, 12, ui.muted))),
			layout.Rigid(service("Monitor", ui.data.MonitorStatus)),
			layout.Rigid(service("Relay", ui.data.RelayStatus)),
		)
	}))
}

func (ui *nativeUI) toolbar(gtx layout.Context) layout.Dimensions {
	count := fmt.Sprint(len(ui.data.Accounts))
	if len(ui.visible) != len(ui.data.Accounts) {
		count = fmt.Sprintf("%d of %s", len(ui.visible), count)
	}
	status := ui.label(ui.busy, 13, ui.muted)
	if ui.busy == "" && ui.accounts.notice != "" && gtx.Now.Before(ui.accounts.noticeUntil) {
		gtx.Execute(op.InvalidateCmd{At: ui.accounts.noticeUntil})
		status = row(5, glyph(ui.icons.done, 16, ui.green), ui.label(ui.accounts.notice, 13, ui.green))
	}
	items := []layout.FlexChild{
		layout.Rigid(ui.strong("Profiles", 21, ui.theme.Fg)),
		layout.Rigid(ui.badge(count, ui.muted, ui.bar)),
		layout.Flexed(1, align(layout.E, status)),
		layout.Rigid(ui.search),
		layout.Rigid(ui.button(&ui.refresh, ui.icons.refresh, "Refresh", false, ui.busy == "")),
	}
	if gtx.Constraints.Max.X >= gtx.Dp(900) {
		items = append(items, layout.Rigid(ui.button(&ui.proxyOpen, ui.icons.key, "Proxy manager", false, ui.busy == "")))
	}
	if len(ui.data.Accounts) > 0 {
		items = append(items, layout.Rigid(ui.button(&ui.accounts.login, ui.icons.add, "Sign in", true, ui.busy == "")))
	}
	return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(10)}.Layout(gtx, items...)
}
