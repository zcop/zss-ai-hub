package tui

const (
	menuManager byte = 0xc0 + iota
	menuDaemon
	menuDisplay
	menuFeatures
)

const (
	editMode byte = 0xd0 + iota
	editQuotaPause
	editDaemonPolicy
	editAdvancedPolicy
	editPreset
	clearBad
	captureWorking
	acknowledgeRestart
	setPriority
	clearPriority
)

type item struct {
	key         byte
	title, hint string
}

var backToSettings = item{0, "< Back to Settings", "Return to the settings sections."}

// Settings rows point to their submenus. Keep menu-specific keys such
// as P scoped to the current menu.
var menus = map[byte][]item{
	keyF2: {
		{'N', "Sign in to an account", "Choose OpenAI Codex or Google Antigravity."},
		{'J', "Re-login", "Renew credentials for the selected profile."},
		{'I', "Import an existing login", "Use the current Codex login or a saved AGY .gemini folder."},
		{'L', "Rename selected profile...", "Give this profile a readable local name."},
		{'A', "Activate selected account", "Make this profile active for its provider."},
		{'R', "Switch to [Next]", "Activate the next eligible standby."},
		{'P', "Set priority", "Prefer this profile when eligible for a switch."},
		{'E', "Enable or disable account", "Include or exclude this profile from rotation."},
		{'M', "Start a one-hour hold", "Pause rotation and scheduled checks for one hour."},
		{'C', "Clear holds and errors", "Clear holds and failure counts. Keep usage data."},
		{'D', "Remove account...", "Confirm by name. ZAI keeps a recovery copy."},
	},
	keyF3: {
		{'V', "View cached quota pools", "View saved quotas, credits and reset times."},
		{'U', "Refresh live usage", "Check this account. Auto mode may switch profiles."},
		{keyRefill, "Use reset credit", "List reset credits for the selected Codex profile."},
		{startWeekly, "Start weekly windows", "Ping full Codex profiles without a weekly reset."},
		{'?', "Preview next switch", "Preview failover using saved quota readings."},
		{'#', "Available models", "List models for this profile using the provider CLI."},
	},
	keyF5: {
		{menuManager, "Manager", "Features, monitoring, live home and credentials."},
		{keyF4, "Switching and quota", "F4 opens switching, selection and quota rules."},
		{keyF6, "Relay and monitor", "F6 opens HTTPS relay and monitoring controls."},
		{menuDaemon, "Daemon and proxies", "Codex daemon, proxy manager and legacy proxy."},
		{menuDisplay, "Display", "Sorting and redraw timing for this dashboard."},
	},
	menuManager: {
		{'G', "Features and startup...", "Dashboard, refresh, weekly window start, log watch, proxy and startup."},
		{'H', "Paths and credentials...", "View local paths, storage and CLI commands."},
		{'6', "Capture live token", "Save refreshed credentials to the active profile."},
		backToSettings,
	},
	keyF4: {
		{'F', "Quota and strategy...", "Choose strategy, pools, threshold and freshness."},
		{'W', "Switch mode", "Toggle automatic or manual switching."},
		{'B', "Quota policy", "Pause or resume quota rules without losing them."},
		{'1', "Failover presets...", "Review Manual, Balanced or Aggressive settings."},
		{'O', "Daemon policy", "Cycle graceful, restart and ignore policies."},
		{'Z', "Error failover and routing...", "Set failed checks before switching, review quota and fallback."},
		{'?', "Preview next switch", "Evaluate failover without switching."},
		backToSettings,
	},
	keyF6: {
		{'2', "Service status...", "Inspect relay, monitor, daemon and legacy proxy."},
		{'8', "Automatic startup", "Toggle startup. Running services stay unchanged."},
		{'7', "Start both and minimize", "Run relay and monitor and return to the shell."},
		{'9', "Start HTTPS relay", "Run the HTTPS relay and stay in the dashboard."},
		{'0', "Stop background relay...", "Stop only the relay. Close attached clients first."},
		{'X', "Background monitor", "Move monitoring here or into the background."},
		{'/', "Relay launch options...", "View model, resume, fork and relay check commands."},
		backToSettings,
	},
	menuDaemon: {
		{'3', "Restart Codex daemon", "Restart the standalone app-server daemon."},
		{'Y', "Acknowledge restart", "Clear the log-watch warning after restarting Codex."},
		{'4', "Legacy HTTP proxy", "Keep the legacy proxy off for the HTTPS relay."},
		{'5', "Legacy config link", "Link or unlink chatgpt_base_url in config.toml."},
		{'P', "Proxy manager...", "Manage proxies, pools, routes and failover."},
		backToSettings,
	},
	menuDisplay: {
		{'S', "Sort accounts", "Cycle visible columns or click a header to sort."},
		{'-', "Reverse sort", "Reverse the order. Missing values stay last."},
		{'T', "Redraw interval", "Change redraw timing. Live checks stay unchanged."},
		backToSettings,
	},
}

var menuTabs = [...]byte{keyF2, keyF3, keyF5}

// Keep hit testing, paging and shortcuts on the same provider-specific rows.
func (d *dashboard) menuItems() []item {
	kind := d.panel.kind
	menu := menus[kind]
	if d.panel.provider != agyID || kind != keyF3 && kind != keyF4 && kind != menuManager {
		return menu
	}
	visible := make([]item, 0, len(menu))
	for _, entry := range menu {
		switch entry.key {
		case keyRefill, startWeekly, '1', 'O', 'Z', '6':
			continue
		}
		visible = append(visible, entry)
	}
	return visible
}

func menuTab(kind byte) byte {
	for _, entry := range menus[keyF5] {
		if kind == entry.key {
			return keyF5
		}
	}
	return kind
}

func (d *dashboard) menu(key byte) {
	if key == '\t' || key == keyBackTab {
		step, current := 1, len(menuTabs)-1
		if key == keyBackTab {
			step, current = -1, 0
		}
		for i, tab := range menuTabs {
			if tab == menuTab(d.panel.kind) {
				current = i
			}
		}
		key = menuTabs[(current+step+len(menuTabs))%len(menuTabs)]
	}
	d.panel = panel{kind: key}
	if len(menus[key]) > 0 {
		p, _ := d.selected()
		d.panel.id, d.panel.provider = p.ID, p.Provider
		d.panel.nextID = d.selectedNextID()
		if key == keyF2 {
			// A background refresh must never reverse the displayed action.
			d.panel.action = setPriority
			if p.Priority {
				d.panel.action = clearPriority
			}
		}
	}
}

func (d *dashboard) backToSettings() {
	child := d.panel.kind
	d.menu(keyF5)
	for i, entry := range menus[keyF5] {
		if entry.key == child {
			d.panel.offset = i
			return
		}
	}
}

func (d *dashboard) menuRange(menu []item) (int, int) {
	n := min(len(menu), max(minRows, d.height)-4)
	start := min(max(0, d.panel.offset-n+1), len(menu)-n)
	return start, start + n
}

func (d *dashboard) menuKey(key byte) (byte, bool) {
	v := &d.panel
	menu := d.menuItems()
	first, end := d.menuRange(menu)
	section := v.kind != keyF5 && menuTab(v.kind) == keyF5
	if v.kind == keyF3 && v.provider != agyID && key == 'P' {
		key = startWeekly
	}
	if key == startWeekly {
		d.panel = panel{}
		return key, true
	}
	switch {
	case key == keyF1 || key == 'q' || key == 'Q':
		d.panel = panel{}
		return key, true
	case section && (key == 27 || key == keyLeft || key == keyF5):
		d.backToSettings()
	case key == 27 || key == v.kind && !section:
		d.panel = panel{}
	case key >= keyF2 && key <= keyF6 || key == '\t' || key == keyBackTab:
		d.menu(key)
	case key == keyLeft:
		d.menu(keyBackTab)
	case key == keyRight && v.kind != keyF5:
		d.menu('\t')
	case key == keyUp || key == 'k':
		v.offset = (v.offset + len(menu) - 1) % len(menu)
	case key == keyDown || key == 'j':
		v.offset = (v.offset + 1) % len(menu)
	case key == keyHome:
		v.offset = 0
	case key == keyEnd:
		v.offset = len(menu) - 1
	case key == keyPageUp:
		v.offset = max(0, v.offset-(end-first))
	case key == keyPageDown:
		v.offset = min(len(menu)-1, v.offset+(end-first))
	default:
		if key == '\r' || key == '\n' || key == keyRight {
			key = menu[v.offset].key
			if v.kind == keyF5 {
				d.menu(key)
				return 0, false
			}
			if key == 0 {
				d.backToSettings()
				return 0, false
			}
		} else {
			if key >= 'a' && key <= 'z' {
				key -= 'a' - 'A'
			}
			visible := false
			for _, entry := range menu[first:end] {
				if key == entry.key && key != 0 && key < 128 {
					visible = true
				}
			}
			if !visible {
				return 0, false
			}
		}
		if key == 'R' && v.nextID != d.selectedNextID() {
			d.panel = panel{kind: panelNotice, text: "Next profile changed. Review the list again."}
			return 0, false
		}
		if key == 'P' && v.kind == keyF2 {
			key = v.action
		}
		d.panel = panel{}
		return key, true
	}
	return 0, false
}
