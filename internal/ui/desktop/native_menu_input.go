package desktop

import (
	"image"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"
)

type menuItem struct {
	value                         string
	choose                        func()
	kind, title, shortcut, reason string
	icon                          *widget.Icon
	click                         widget.Clickable
}

type accountMenu struct {
	tab          int
	parent       func()
	items        []*menuItem
	selection    string
	target       profileRef
	profileStart int
	anchor       *image.Point
	index        int
	hover        *menuItem
	body         widget.Clickable
}

func (m *accountMenu) add(kind, title, shortcut string, icon *widget.Icon, reason string) {
	m.items = append(m.items, &menuItem{kind: kind, title: title, shortcut: shortcut, icon: icon, reason: reason})
}

func (ui *nativeUI) openMenu() {
	ui.accounts.menu = ui.accountChoices()
}

// Direct shortcuts and the Accounts menu observe the same disabled states.
func (ui *nativeUI) accountChoices() *accountMenu {
	m := new(accountMenu)
	m.add("login", "Sign in", "N", ui.icons.add, "")
	m.add("import", "Import profile", "I", ui.icons.folder, "")
	if ui.data.SwitchSupported {
		for _, p := range ui.data.Accounts {
			if p.Provider == "codex" {
				m.add("start-weekly", "Start weekly windows", "P", ui.icons.usage, "")
				break
			}
		}
	}
	if p := ui.selectedAccount(); p != nil {
		ui.addProfileChoices(m, p)
	}
	return m
}

func (ui *nativeUI) addPriority(m *accountMenu, p *nativeAccount) {
	if p.Priority {
		m.add("clear-priority", "Clear priority", "", ui.icons.unstar, "")
	} else {
		m.add("set-priority", "Set priority", "", ui.icons.star, "")
	}
}

// Context actions are scoped to the clicked profile. Switching to the
// provider's next standby is available through the main Accounts menu.
func (ui *nativeUI) addProfileChoices(m *accountMenu, p *nativeAccount) {
	m.profileStart, m.target = len(m.items), p.ref()
	m.selection = nativeTitle(p.Provider) + "   /   " + p.Name
	relogin, activate, next, remove, hold := "", "", "", "", ""
	if p.Provider == "codex" && !ui.data.SwitchSupported {
		relogin = "Unavailable on Windows"
		activate = "Unavailable on Windows"
	}
	if p.Active {
		remove = "Active"
		if activate == "" {
			activate = "Already active"
		}
	} else if activate == "" {
		switch {
		case !p.Enabled:
			activate = "Disabled"
		case p.CooldownUntil != nil && p.CooldownUntil.After(time.Now()):
			activate = "On hold"
		case p.Health != "ready" && p.Label != "ready":
			activate = "Sync usage first"
		}
	}
	if ui.data.nextFor(p.Provider) == nil {
		next = "No standby"
	}
	if p.Provider == "codex" && !ui.data.SwitchSupported {
		next = "Unavailable on Windows"
	}
	if !p.Enabled {
		hold = "Disabled"
	}
	if m.anchor != nil {
		ui.addPriority(m, p)
		m.add("check", "Sync usage", "", ui.icons.usage, hold)
		m.add("switch", "Activate", "A", ui.icons.activate, activate)
	}
	m.add("relogin", "Re-login", "Shift+J", ui.icons.key, relogin)
	m.add("rename", "Rename", "L", ui.icons.edit, "")
	if m.anchor == nil {
		ui.addPriority(m, p)
		m.add("switch", "Activate", "A", ui.icons.activate, activate)
		m.add("next", "Switch to next", "R", ui.icons.swap, next)
	}
	if p.Enabled {
		m.add("disable", "Disable", "E", ui.icons.power, "")
	} else {
		m.add("enable", "Enable", "E", ui.icons.power, "")
	}
	m.add("hold", "Hold for one hour", "M", ui.icons.hold, hold)
	if p.Provider == "codex" {
		m.add("clear-bad", "Clear holds and errors", "C", ui.icons.restore, "")
	} else {
		if p.CooldownUntil == nil || !p.CooldownUntil.After(time.Now()) {
			hold = "No hold"
		}
		m.add("clear-hold", "Clear hold", "C", ui.icons.restore, hold)
	}
	m.add("remove", "Remove profile", "D", ui.icons.remove, remove)
}

func accountShortcut(gtx layout.Context, shortcut string) bool {
	if shortcut == "" {
		return false
	}
	if shortcut == "Shift+J" {
		return pressed(gtx, "J", key.ModShift)
	}
	return pressed(gtx, key.Name(shortcut), 0)
}

func (ui *nativeUI) profileShortcut(gtx layout.Context) bool {
	if ui.selectedAccount() == nil {
		return false
	}
	for _, shortcut := range []string{"Shift+J", "L", "A", "R", "E", "M", "C", "D"} {
		if !accountShortcut(gtx, shortcut) {
			continue
		}
		m := ui.accountChoices()
		for _, item := range m.items {
			if item.shortcut == shortcut {
				if item.reason != "" {
					ui.accounts.menu = m
				} else {
					ui.openAccount(item.kind)
				}
				return true
			}
		}
	}
	return false
}

func (ui *nativeUI) menuInput(gtx layout.Context, m *accountMenu) {
	_, outside := contextPress(gtx, &ui.accounts.outside)
	if outside || m.target.id != "" && (m.target != ui.selected || ui.selectedAccount() == nil) ||
		ui.accounts.outside.Clicked(gtx) {
		ui.accounts.menu = nil
		return
	}
	if pressed(gtx, key.NameEscape, 0) {
		ui.accounts.menu = nil
		if m.parent != nil {
			m.parent()
		}
		return
	}
	if m.anchor == nil {
		if pressed(gtx, key.NameLeftArrow, 0) {
			if m.parent != nil {
				m.parent()
			} else {
				ui.openTab((m.tab + len(dashboardTabs) - 1) % len(dashboardTabs))
			}
			return
		}
		if pressed(gtx, key.NameRightArrow, 0) {
			ui.openTab((m.tab + 1) % len(dashboardTabs))
			return
		}
	}
	dir := 0
	if pressed(gtx, key.NameDownArrow, 0) || pressed(gtx, key.NameTab, 0) {
		dir = 1
	}
	if pressed(gtx, key.NameUpArrow, 0) || pressed(gtx, key.NameTab, key.ModShift) {
		dir = -1
	}
	// Use one highlighted item for both mouse and keyboard activation.
	// A stationary pointer must not override the arrow keys.
	var hover *menuItem
	for i, item := range m.items {
		if item.reason != "" {
			continue
		}
		if item.click.Clicked(gtx) {
			ui.chooseItem(item)
			return
		}
		if item.click.Hovered() {
			hover = item
			if hover != m.hover {
				m.index = i
			}
		}
	}
	m.hover = hover
	if dir != 0 {
		for range m.items {
			m.index = (m.index + dir + len(m.items)) % len(m.items)
			if m.items[m.index].reason == "" {
				break
			}
		}
	}
	enter := pressed(gtx, key.NameReturn, 0) || pressed(gtx, key.NameEnter, 0) || pressed(gtx, key.NameSpace, 0)
	for i, item := range m.items {
		if item.reason != "" {
			continue
		}
		if i == m.index && enter || accountShortcut(gtx, item.shortcut) {
			ui.chooseItem(item)
			return
		}
	}
}
