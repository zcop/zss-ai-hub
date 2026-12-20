package tui

import (
	"context"
	"errors"
	"strconv"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/relay"
	"zss.local/zai/internal/services"
)

var redrawIntervals = [...]time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second}

// A stopped monitor cannot promise a next check. Keep the deadline intact
// because the manager also uses it to judge the freshness of a 429.
func (d *dashboard) showSchedule() bool {
	return d.monitor == "" || d.monitor == "running"
}

func (d *dashboard) monitorLabel() string {
	if d.monitor == "running" {
		if d.monitorForeground {
			return "dashboard"
		}
		if d.monitorPID > 0 {
			return "bg #" + strconv.Itoa(d.monitorPID)
		}
	}
	return d.monitor
}

func (d *dashboard) setMonitor(state monitor.State) {
	d.monitor = state.Status
	d.monitorPID = state.PID
	d.monitorFailed = state.LastError != ""
	d.monitorWatch = state.Watch
	d.monitorForeground = state.Foreground
}

func (d *dashboard) watchStatus() string {
	switch {
	case d.monitor == "" || d.monitor == "unknown":
		return "Quota log watch   unknown"
	case !d.monitorWatch:
		return "Quota log watch   off"
	case d.monitor == "stopping":
		return "Quota log watch   stopping"
	case d.relay.Status == "running" || d.relay.Status == "stopping":
		return "Quota log watch   paused while relay runs"
	case d.relay.Status == "unknown":
		return "Quota log watch   on (relay status unknown)"
	default:
		return "Quota log watch   on (standalone only)"
	}
}

const stopBeforeWatch = "Stop the monitor with Ctrl+X before enabling watch."

func (d *dashboard) canStartWatch() bool {
	switch d.monitor {
	case "running":
		d.message = stopBeforeWatch
		if d.monitorWatch {
			d.message = d.watchStatus()
		}
	case "stopping":
		d.message = "Wait for the monitor to stop before starting."
	default:
		return true
	}
	return false
}

func startupLabel(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}

// Schedule startup once, after the first interactive dashboard load.
// A redraw or return from the sign-in prompt must never restart a service.
func (d *dashboard) onOpen() operation {
	if d.startupChecked {
		return nil
	}
	d.startupChecked = true
	if d.autoStart {
		return d.changeService('9', true)
	}
	return nil
}

// The operation worker owns this result until the event loop receives its
// completion. Keep changes to UI state in the event loop.
type serviceUpdate struct {
	state     services.State
	autoStart *bool
	close     bool
	daemon    *manager.DaemonStatus
	proxyLink string
}

const busyRelay = "Relay busy. Close attached clients and retry."

func (d *dashboard) changeService(key byte, autoStart bool) operation {
	if d.relay.Proxy && (key == '8' || key == '9' || key == '7' || key == 'Q') {
		d.message = "Run zai disable proxy, then zai stop proxy."
		return nil
	}
	if key == 'W' && !d.canStartWatch() {
		return nil
	}
	update := &serviceUpdate{}
	foreground := d.foreground
	d.serviceRequest, d.busy = update, true
	switch key {
	case startLegacy, stopLegacy, linkLegacy, unlinkLegacy:
		d.message = "Updating legacy HTTP proxy"
		return update.legacyProxyChange(key)
	case moveMonitorHere:
		d.message = "Moving monitoring to this dashboard"
		expected := d.monitorHandoff
		return func(ctx context.Context, m *manager.Manager) string {
			return update.takeMonitor(ctx, m, foreground, expected)
		}
	case 'X':
		d.message = "Starting foreground monitor"
		return func(ctx context.Context, m *manager.Manager) string {
			if foreground == nil {
				return "Foreground monitoring requires an open dashboard."
			}
			state, err := foreground.start(ctx, m)
			update.state.Monitor = state
			if err != nil || !foreground.running() {
				return "Could not start foreground monitoring. Press 2 for status."
			}
			return "Foreground monitoring started. X moves it to the background."
		}
	case 'q':
		d.message = "Moving usage monitor to background"
		return func(ctx context.Context, m *manager.Manager) string {
			return update.detachAndClose(ctx, m, foreground)
		}
	case '6':
		d.message = "Saving automatic startup"
		return func(ctx context.Context, m *manager.Manager) string {
			enabled := !autoStart
			if err := m.SetAutoStart(ctx, enabled); err != nil {
				return "Could not save automatic startup."
			}
			update.autoStart = &enabled
			return "Automatic startup " + startupLabel(enabled) + ". Services unchanged."
		}
	case '3':
		d.message = "Restarting standalone Codex daemon"
		return func(ctx context.Context, m *manager.Manager) string {
			state, err := m.ControlDaemon(ctx, "restart", "")
			switch {
			case err != nil && state == "busy":
				return "Daemon busy. Wait for active turns to finish."
			case errors.Is(err, manager.ErrProfileBusy):
				return "Wait for the profile check to finish."
			case err != nil:
				return "Restart failed. Run zai status daemon."
			default:
				if err := m.AcknowledgeWatchRestart(ctx); err != nil {
					return "Daemon restarted. Press Y to acknowledge the restart."
				}
				return "Standalone Codex daemon restarted - " + state
			}
		}
	case '0':
		d.message = "Stopping usage monitor"
		return func(ctx context.Context, m *manager.Manager) string {
			state, err := monitor.Stop(ctx, m.Root())
			if err != nil {
				return "Monitor action failed. Check zai status monitor."
			}
			update.state.Monitor = state
			return "Usage monitor " + state.Status
		}
	case '8':
		d.message = "Stopping HTTPS relay"
		return func(ctx context.Context, m *manager.Manager) string {
			state, err := relay.Stop(ctx, m.Root())
			if errors.Is(err, relay.ErrBusy) {
				return busyRelay
			}
			if err != nil {
				return "Relay action failed. Check zai status relay."
			}
			update.state.Relay = state
			return "HTTPS relay " + state.Status
		}
	case 'Q':
		d.message = "Stopping HTTPS relay and usage monitor"
		return func(ctx context.Context, m *manager.Manager) string {
			owner, err := monitor.Status(m.Root())
			if err != nil {
				return "Could not verify monitor status. Press 2 for details."
			}
			if owner.Foreground && !foreground.running() {
				return "Another dashboard owns monitoring. Close it before quitting."
			}
			err = services.StopBoth(ctx, m)
			if errors.Is(err, relay.ErrBusy) {
				return busyRelay
			}
			if err != nil {
				return "Could not stop both services. Press 2 for status."
			}
			update.close = true
			return ""
		}
	}
	d.message = "Starting background services"
	return func(ctx context.Context, m *manager.Manager) string {
		return update.start(ctx, m, key, autoStart, foreground)
	}
}

func startOptions(key byte, autoStart bool) (string, services.Options) {
	target := "relay"
	switch key {
	case '1', 'W':
		target = "monitor"
	case '7':
		target = "both"
	}
	return target, services.Options{Watch: key == 'W', ExpectedAutoStart: &autoStart}
}

func (u *serviceUpdate) start(ctx context.Context, m *manager.Manager, key byte, autoStart bool, foreground *foregroundControl) string {
	target, opts := startOptions(key, autoStart)
	launch := func() (services.State, error) { return services.Start(ctx, m, target, opts) }
	var state services.State
	var err error
	moving := foreground.running() && (target != "relay" || autoStart)
	if moving {
		state, err = foreground.handoff(ctx, m, launch)
	} else {
		state, err = launch()
	}
	u.state = state
	if err != nil {
		if errors.Is(err, services.ErrStartupChanged) {
			return "Automatic startup changed. Check F6 and retry."
		}
		if errors.Is(err, monitor.ErrForegroundActive) {
			return "A dashboard owns the monitor. Move it to the background there with X."
		}
		if moving {
			return foreground.startFailureMessage("Could not move the monitor. Press 2 for status.")
		}
		if opts.Watch && state.Monitor.Status == "running" && !state.Monitor.Watch {
			return stopBeforeWatch
		}
		if state.Relay.Status == "running" {
			return "Relay running. Monitor startup failed. Press 2."
		}
		if opts.Watch {
			return "Log watch start failed. Press 2 for status."
		}
		if target == "monitor" && !autoStart {
			return "Monitor action failed. Check zai status monitor."
		}
		return "Relay action failed. Check zai status relay."
	}
	u.close = key == '7'
	switch {
	case opts.Watch && state.Relay.Status == "running":
		return "Both running. Log watch paused during relay use."
	case opts.Watch:
		return "Monitor running. Log watch for standalone only."
	case state.Monitor.Status != "" && state.Relay.Status != "":
		return "HTTPS relay and usage monitor running."
	case state.Monitor.Status != "":
		return "Usage monitor " + state.Monitor.Status
	default:
		return "HTTPS relay " + state.Relay.Status
	}
}
