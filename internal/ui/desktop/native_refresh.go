package desktop

import (
	"time"

	"gioui.org/layout"
	"gioui.org/op"
)

const snapshotInterval = 5 * time.Second

// Poll the catalog only. The manager independently schedules provider checks.
// Each read has a private mailbox. Starting an action discards its mailbox so
// an older snapshot can never overwrite a newer result or dismiss a dialog.
func (ui *nativeUI) pollCached(gtx layout.Context) {
	if ui.busy != "" || ui.accounts.dialog != nil || ui.accounts.menu != nil {
		ui.poll = nil
		return
	}
	if ui.poll != nil {
		select {
		case update := <-ui.poll:
			ui.poll = nil
			ui.stale = update.err != nil
			if !ui.stale {
				ui.applySnapshot(update)
			}
			ui.nextPoll = time.Time{}
		default:
			return // completion invalidates the window
		}
	}
	if ui.nextPoll.IsZero() {
		ui.nextPoll = gtx.Now.Add(snapshotInterval)
	}
	if gtx.Now.Before(ui.nextPoll) {
		gtx.Execute(op.InvalidateCmd{At: ui.nextPoll})
		return
	}
	done := make(chan dashboardUpdate, 1)
	ui.poll = done
	withProxy := ui.proxy != nil
	go func() {
		var update dashboardUpdate
		update.data, update.err = ui.readDashboard()
		if withProxy && update.err == nil {
			var data nativeProxySnapshot
			data, update.err = ui.readProxyManager()
			update.proxy = &data
		}
		done <- update
		if ui.ctx.Err() == nil && ui.invalidate != nil {
			ui.invalidate()
		}
	}()
}
