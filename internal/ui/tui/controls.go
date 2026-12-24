package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
)

// A confirmation captures a specific change, never a toggle that could
// reverse itself if another dashboard updates the catalog in the meantime.
func (d *dashboard) confirmAction(key byte) {
	if key == startWeekly {
		d.confirmWeeklyStart()
		return
	}
	if key == 'W' && !d.canStartWatch() {
		return
	}
	v := panel{kind: panelConfirm, action: key}
	switch key {
	case '1', 'W', '0', '8', '3', 'X':
		v.autoStart = d.autoStart
		d.panel = v
		return
	}
	p, ok := d.selected()
	if !ok {
		d.message = "Select a profile first."
		return
	}
	v.id, v.name, v.provider = p.ID, p.Name, p.Provider
	switch key {
	case 'B', 'b':
		if p.Enabled {
			v.action = 'B'
		} else {
			v.action = 'b'
		}
	case 'M', 'm':
		if !p.Enabled {
			d.message = "Enable this profile before placing a hold."
			return
		}
		v.action = 'M'
	case 'C', 'c':
		if p.CooldownUntil == nil || !p.CooldownUntil.After(time.Now()) {
			d.message = "This profile has no manager hold."
			return
		}
		v.action = 'C'
	case clearBad:
		v.action = clearBad
	case 'D', 'd':
		if p.Active {
			d.message = "Switch away before removing an active profile."
			return
		}
		v.action = 'D'
	}
	d.panel = v
}

func (d *dashboard) confirmView() string {
	v := d.panel
	title, note := "", ""
	switch v.action {
	case startWeekly:
		title, note = "Start weekly windows", "Send a small Codex ping to profiles with 100% in both windows and no weekly reset. This uses quota."
	case 'B':
		title, note = "Disable profile", "Removes it from rotation and scheduled checks. Disabling the active profile clears its selection."
	case 'b':
		title, note = "Enable profile", "Enables scheduled checks and clears any manager hold."
	case 'M':
		title, note = "Hold for one hour", "Pauses rotation and scheduled checks for this profile. Its login stays in place."
	case 'C':
		title, note = "Clear manager hold", "Previous check results remain. Press K to check again without switching."
	case clearBad:
		title, note = "Clear holds and failure count", "Clears manager holds and the failed-check counter. Saved quota, provider errors and retry deadlines are preserved."
	case moveMonitorHere, startLegacy, stopLegacy, linkLegacy, unlinkLegacy:
		title, note = serviceConfirmation(v.action)
	case '1':
		title, note = "Start usage monitor", "Checks continue in the background. Auto mode can switch the shared login."
	case 'X':
		title, note = "Start foreground monitor", "Run scheduled usage checks while this dashboard is open. Auto mode can switch profiles after a check."
	case 'W':
		title = "Start monitor with log watch"
		note = "Watch standalone Codex logs for quota errors this run only. Watching pauses while the relay runs. Auto mode can switch profiles."
		if v.autoStart {
			title = "Start both with log watch"
			note = "Automatic startup also starts the HTTPS relay. " + note
		}
	case '0':
		title, note = "Stop usage monitor", "Pauses scheduled checks for all profiles. Manual checks are still available."
	case '3':
		title, note = "Restart standalone Codex daemon", "Uses the shared Codex home. Idle clients may disconnect. Active turns block restart. A stopped daemon will start."
	case '8':
		title, note = "Stop HTTPS relay", "Close all attached clients first. Stopping restores the previous standalone selection if still enabled."
	}
	if v.autoStart && v.action == '1' {
		title, note = "Start both services", "Automatic startup is on. Starting either service starts both the HTTPS relay and monitor. Auto mode can switch all attached clients after a check."
	}
	if v.action == 'D' {
		label := "Type '" + v.name + "' to confirm removal. Recovery copy saved."
		if v.text != "" && !strings.HasPrefix(v.name, v.text) {
			label += "\nName does not match."
		}
		return d.prompt("Remove Profile '"+v.name+"'", label, v.text)
	}
	if v.name != "" {
		title += " / " + v.name
	}
	button := map[byte]string{'8': "Stop relay", moveMonitorHere: "Move here", '3': "Restart"}[v.action]
	if button == "" {
		button = "Confirm"
	}
	return d.dialog(title, []string{note}, []string{button, "Cancel"}, 1-v.offset, "Tab select   Enter confirm   Esc cancel")
}

func (d *dashboard) confirmKey(key byte) operation {
	v := &d.panel
	if v.action != 'D' {
		if d.scrollDialog(key) {
			return nil
		}
		switch key {
		case keyLeft, keyRight, '\t', keyBackTab:
			v.offset = 1 - v.offset
			return nil
		case '\r', '\n', ' ':
			key = "NY"[v.offset]
		}
	}
	if key == 27 || v.action != 'D' && (key == 'n' || key == 'N' || key == 'q' || key == 'Q') {
		d.panel = panel{}
		d.message = "Canceled."
		return nil
	}
	if v.action == 'D' {
		switch key {
		case 8, 127:
			if len(v.text) > 0 {
				v.text = v.text[:len(v.text)-1]
			}
		case '\r', '\n':
			if v.text != v.name || v.text == "" {
				return nil
			}
		default:
			if nameCharacter(key, len(v.text)) {
				v.text += string(key)
			}
		}
		if key != '\r' && key != '\n' {
			return nil
		}
	} else if key != 'y' && key != 'Y' {
		return nil
	}

	action, id, autoStart, provider := v.action, v.id, v.autoStart, v.provider
	d.panel = panel{}
	if action == startWeekly {
		d.busy = true
		d.message = "Starting weekly windows"
		return func(ctx context.Context, m *manager.Manager) string {
			report, err := m.StartWeeklyWindows(ctx)
			if err != nil {
				return "Could not start weekly windows."
			}
			if len(report.Results) == 0 {
				return "No full profile needs a weekly start."
			}
			counts := make(map[string]int)
			for _, item := range report.Results {
				counts[item.Outcome]++
			}
			var summary []string
			for _, outcome := range []string{"failed", "unverified", "started", "skipped"} {
				if counts[outcome] > 0 {
					summary = append(summary, fmt.Sprintf("%d %s", counts[outcome], outcome))
				}
			}
			return "Weekly windows  " + strings.Join(summary, ", ")
		}
	}
	switch action {
	case '1', 'W', '0', '8', '3', 'X', moveMonitorHere, startLegacy, stopLegacy, linkLegacy, unlinkLegacy:
		return d.changeService(action, autoStart)
	}
	return d.updateProfile(action, id, provider)
}

func (d *dashboard) updateProfile(action byte, id, provider string) operation {
	d.busy = true
	d.message = "Updating profile"
	return d.profileAction(provider, func(ctx context.Context, m *manager.Manager) string {
		var p manager.Profile
		var err error
		var result string
		switch action {
		case setPriority, clearPriority:
			p, err = m.SetPriorityByID(ctx, id, action == setPriority)
			result = "Cleared priority for"
			if p.Priority {
				result = "Set priority for"
			}
		case 'B', 'b':
			p, err = m.SetEnabledByID(ctx, id, action == 'b')
			result = "Disabled"
			if p.Enabled {
				result = "Enabled"
			}
		case 'M':
			p, err = m.CooldownByID(ctx, id, time.Hour)
			result = "One-hour hold started for"
		case 'C':
			p, err = m.ClearHoldByID(ctx, id)
			result = "Cleared manager hold for"
		case clearBad:
			p, err = m.ClearBad(ctx, "@"+id)
			result = "Cleared holds and failure count for"
		case 'D':
			p, err = m.RemoveByID(ctx, id)
			result = "Removed"
		}
		if errors.Is(err, manager.ErrProfileUnavailable) {
			return "Profile changed. Review the list again."
		}
		if err != nil {
			return "Could not update the profile. Review its status."
		}
		return result + " " + p.Name
	})
}
