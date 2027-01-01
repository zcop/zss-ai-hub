package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gioui.org/io/event"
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
	display displayOptions
	nav     navigation
	nativeStyle
	ctx                  context.Context
	run                  func(context.Context, []string) ([]byte, error)
	invalidate           func()
	data                 nativeWindowSnapshot
	result               chan dashboardUpdate
	poll                 chan dashboardUpdate
	nextPoll             time.Time
	stale                bool
	startup              string
	busy, err            string
	selected             profileRef
	visible              []*nativeAccount
	filter               widget.Editor
	clearFilter          widget.Clickable
	rows                 map[profileRef]*widget.Clickable
	list                 widget.List
	refresh, syncAll, next, check widget.Clickable
	syncOnStart                   bool
	syncProgress                  chan dashboardUpdate
	proxyOpen            widget.Clickable
	paths                providerPaths
	accounts             accountControls
	proxy                *nativeProxyManager
	signIn               func(context.Context, []string) ([]byte, error)
}

type profileRef struct{ provider, id string }

type dashboardUpdate struct {
	show                 func()
	paths                providerPaths
	data                 nativeWindowSnapshot
	proxy                *nativeProxySnapshot
	err                  error
	busy, notice         string
	weekly, startup      string
	priorityNotice       string
	focus                profileRef
	autoCheck            profileRef
	accountAction, saved bool
}

func (ui *nativeUI) initialize() {
	ui.busy = "Loading profiles…"
	go func() {
		notice, paths := startupSettings(ui.ctx, ui.run)
		data, err := ui.readDashboard()
		if err != nil {
			err = errors.New("Could not load the profile list. Check the ZAI installation and refresh.")
		}
		if err == nil && data.AutoStart && data.SwitchSupported && !data.RelayProxy && !data.RelayTemporary &&
			(data.RelayStatus == "stopped" || data.MonitorStatus == "stopped") {
			args := (action{Action: "start", Service: "relay", AutoStart: &data.AutoStart}).arguments()
			if _, startErr := ui.run(ui.ctx, args); startErr != nil {
				err = errors.New("Automatic startup did not complete. Check Services.")
			}
			if fresh, readErr := ui.readDashboard(); readErr == nil {
				data = fresh
			}
		}
		if paths != nil && paths["codex"].Path == "" {
			notice = "Codex CLI unavailable. Open Settings → Providers to choose its executable."
		} else if paths != nil && paths["antigravity"].Path == "" && notice == "" {
			for _, p := range data.Accounts {
				if p.Provider == "antigravity" && p.Enabled {
					notice = "AGY CLI unavailable. Open Settings → Providers to choose it when installed."
					break
				}
			}
		}
		ui.sendUpdate(dashboardUpdate{data: data, err: err, startup: notice, paths: paths})
	}()
}

func newNativeUI(ctx context.Context, cli string) *nativeUI {
	ui := &nativeUI{
		ctx: ctx, nativeStyle: newNativeStyle(),
		run:          func(ctx context.Context, args []string) ([]byte, error) { return command(ctx, cli, args) },
		rows:         make(map[profileRef]*widget.Clickable),
		result:       make(chan dashboardUpdate, 1),
		syncProgress: make(chan dashboardUpdate, 1),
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
	ui.poll = nil
	ui.startup = ""
	switch a.Action {
	case "snapshot":
		ui.busy = "Refreshing…"
	case "check":
		ui.busy = "Syncing usage…"
	case "next":
		ui.busy = "Switching…"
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
		if a.Action != "snapshot" && a.Action != "proxy-overview" {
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
		if strings.HasPrefix(a.Action, "proxy-") {
			var proxyData nativeProxySnapshot
			proxyData, err = ui.readProxyManager()
			if err == nil {
				update.proxy = &proxyData
			}
		} else {
			update.data, err = ui.readDashboard()
		}
		if err != nil {
			update.err = errors.New("Could not read ZAI data. Check the ZAI installation and refresh.")
		}
		ui.sendUpdate(update)
	}()
}

func syncBusyLabel(done, total int) string {
	if total <= 1 {
		return "Syncing usage…"
	}
	return fmt.Sprintf("Syncing usage (%d/%d)…", done, total)
}

func syncedNotice(count int) string {
	if count == 1 {
		return "Synced 1 profile"
	}
	return fmt.Sprintf("Synced %d profiles", count)
}

func (ui *nativeUI) sendProgress(update dashboardUpdate) {
	if ui.syncProgress == nil {
		return
	}
	select {
	case <-ui.syncProgress:
	default:
	}
	select {
	case ui.syncProgress <- update:
	default:
	}
	if ui.ctx.Err() == nil && ui.invalidate != nil {
		ui.invalidate()
	}
}

func (ui *nativeUI) clearProgress() {
	if ui.syncProgress == nil {
		return
	}
	select {
	case <-ui.syncProgress:
	default:
	}
}

func (ui *nativeUI) startSyncAll() {
	if ui.busy != "" {
		return
	}
	targets := make([]profileRef, 0, len(ui.data.Accounts))
	for _, p := range ui.data.Accounts {
		if p.Enabled {
			targets = append(targets, p.ref())
		}
	}
	if len(targets) == 0 {
		return
	}
	ui.err = ""
	ui.poll = nil
	ui.startup = ""
	ui.accounts.notice = ""
	ui.clearProgress()
	ui.busy = syncBusyLabel(0, len(targets))
	go func() {
		var mu sync.Mutex
		var wg sync.WaitGroup
		var update dashboardUpdate
		var done, failed int
		var lastErr, readErr error
		total := len(targets)
		for _, ref := range targets {
			wg.Add(1)
			go func(ref profileRef) {
				defer wg.Done()
				if ui.ctx.Err() != nil {
					return
				}
				var checkErr error
				args := (action{Action: "check", ID: ref.id, Provider: ref.provider}).arguments()
				if args == nil {
					checkErr = errors.New("unavailable")
				} else {
					_, checkErr = ui.run(ui.ctx, args)
				}
				if ui.ctx.Err() != nil {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				done++
				if checkErr != nil {
					failed++
					lastErr = checkErr
				}
				data, err := ui.readDashboard()
				readErr = err
				if err == nil {
					update.data = data
				}
				if done < total {
					ui.sendProgress(dashboardUpdate{data: update.data, busy: syncBusyLabel(done, total)})
				}
			}(ref)
		}
		wg.Wait()
		if ui.ctx.Err() == nil {
			switch {
			case readErr != nil:
				update.err = errors.New("Could not read ZAI data. Check the ZAI installation and refresh.")
			case failed == total:
				update.err = errors.New((accountRequest{kind: "check"}).failure(lastErr))
			case failed > 0:
				update.err = fmt.Errorf("Synced %d of %d profiles (%d failed).", total-failed, total, failed)
			default:
				update.notice = syncedNotice(total)
			}
		}
		ui.clearProgress()
		ui.sendUpdate(update)
	}()
}

func (ui *nativeUI) applyUpdate(update dashboardUpdate) {
	ui.busy, ui.err = "", ""
	ui.stale = false
	ui.nextPoll = time.Time{}
	ui.startup = update.startup
	ui.clearProgress()
	if update.paths != nil {
		ui.paths = update.paths
	}
	if update.err != nil {
		ui.err = update.err.Error()
	} else if update.notice != "" {
		ui.accounts.notice = update.notice
		ui.accounts.noticeUntil = time.Now().Add(4 * time.Second)
	}
	if update.accountAction {
		ui.finishAccount(update)
	}
	ui.applySnapshot(update)
	if update.show != nil {
		update.show()
	}
	if ui.syncOnStart {
		ui.syncOnStart = false
		if update.err == nil && ui.busy == "" && ui.accounts.dialog == nil && ui.ctx.Err() == nil {
			ui.startSyncAll()
			if ui.busy != "" {
				return
			}
		}
	}
	if update.autoCheck.id != "" && ui.busy == "" && ui.accounts.dialog == nil && ui.ctx.Err() == nil {
		enabled := true
		for _, p := range ui.data.Accounts {
			if p.ref() == update.autoCheck {
				enabled = p.Enabled
				break
			}
		}
		if enabled {
			ui.start(action{Action: "check", ID: update.autoCheck.id, Provider: update.autoCheck.provider})
		}
	}
}

func (ui *nativeUI) applySnapshot(update dashboardUpdate) {
	if update.proxy != nil && ui.proxy != nil {
		ui.proxy.replace(*update.proxy)
	}
	if update.data.Accounts == nil {
		return
	}
	ui.data = update.data
	if update.focus.id != "" {
		ui.selected = update.focus
		if update.priorityNotice == "" {
			ui.filter.SetText("")
		}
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
	if ui.busy == "" && (ui.proxyOpen.Clicked(gtx) || !gtx.Focused(&ui.filter) && pressed(gtx, "P", 0)) {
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
		ui.syncAll.Clicked(gtx)
		ui.check.Clicked(gtx)
		ui.next.Clicked(gtx)
		return
	}
	if ui.refresh.Clicked(gtx) {
		ui.start(action{Action: "snapshot"})
	}
	if ui.syncAll.Clicked(gtx) {
		ui.startSyncAll()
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
	if !ui.contextInput(gtx) {
		ui.handleClicks(gtx)
	}
	select {
	case update := <-ui.result:
		ui.applyUpdate(update)
	default:
		select {
		case progress := <-ui.syncProgress:
			if ui.busy != "" {
				ui.busy = progress.busy
				ui.applySnapshot(progress)
			}
		default:
		}
	}
	ui.pollCached(gtx)
	header := gtx
	if ui.accounts.dialog != nil {
		header = gtx.Disabled()
	}
	if ui.accounts.dialog != nil || ui.accounts.menu != nil {
		defer ui.accountOverlay(gtx)
		gtx = gtx.Disabled()
	} else if ui.proxy == nil {
		event.Op(gtx.Ops, &ui.rows)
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
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			header.Constraints = gtx.Constraints
			return ui.topBar(header)
		}),
		layout.Flexed(1, padded(18, 14, content)),
	)
}

func (ui *nativeUI) dashboard(gtx layout.Context) layout.Dimensions {
	children := []layout.FlexChild{layout.Rigid(ui.toolbar)}
	if ui.err != "" {
		children = append(children, layout.Rigid(ui.label(ui.err, 13, ui.red)))
	}
	if ui.startup != "" {
		children = append(children, layout.Rigid(ui.label(ui.startup, 13, ui.muted)))
	}
	if ui.data.MonitorError != "" {
		children = append(children, layout.Rigid(ui.label(ui.data.MonitorError, 13, ui.orange)))
	}
	if ui.data.ClockWarning != "" {
		children = append(children, layout.Rigid(ui.label(ui.data.ClockWarning, 13, ui.orange)))
	}
	if ui.accounts.weekly != "" && gtx.Now.Before(ui.accounts.noticeUntil) {
		gtx.Execute(op.InvalidateCmd{At: ui.accounts.noticeUntil})
		children = append(children, layout.Rigid(ui.label(ui.accounts.weekly, 13, ui.theme.Fg)))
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
		if name == "Monitor" && ui.data.MonitorError != "" {
			state += " · error"
			tone = ui.orange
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
		if ui.data.RelayStatus == "running" && (ui.nav.compact || gtx.Constraints.Max.X >= gtx.Dp(1320)) {
			traffic = fmt.Sprintf("%d clients   %d requests", ui.data.RelayClients, ui.data.RelayRequests)
		}
		if ui.stale {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(ui.brand),
				layout.Flexed(1, align(layout.E, ui.label("Refresh failed · showing cached data", 13, ui.orange))),
			)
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
	hasEnabled := false
	for _, p := range ui.data.Accounts {
		if p.Enabled {
			hasEnabled = true
			break
		}
	}
	items := []layout.FlexChild{
		layout.Rigid(ui.strong("Profiles", 21, ui.theme.Fg)),
		layout.Rigid(ui.badge(count, ui.muted, ui.bar)),
		layout.Flexed(1, align(layout.E, status)),
		layout.Rigid(ui.search),
		layout.Rigid(ui.button(&ui.refresh, ui.icons.refresh, "Refresh", false, ui.busy == "")),
		layout.Rigid(ui.button(&ui.syncAll, ui.icons.usage, "Sync all", false, ui.busy == "" && hasEnabled)),
	}
	if gtx.Constraints.Max.X >= gtx.Dp(900) {
		items = append(items, layout.Rigid(ui.button(&ui.proxyOpen, ui.icons.key, "Proxy manager", false, ui.busy == "")))
	}
	if len(ui.data.Accounts) > 0 {
		items = append(items, layout.Rigid(ui.button(&ui.accounts.login, ui.icons.add, "Sign in", true, ui.busy == "")))
	}
	return layout.Flex{Alignment: layout.Middle, Gap: gtx.Dp(10)}.Layout(gtx, items...)
}
