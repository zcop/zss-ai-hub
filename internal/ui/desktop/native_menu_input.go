package desktop

import (
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"
)

type menuItem struct {
	kind, title, shortcut, reason string
	icon                          *widget.Icon
	click                         widget.Clickable
}

type accountMenu struct {
	items     []*menuItem
	selection string
	index     int
	hover     *menuItem
	body      widget.Clickable
}

func (ui *nativeUI) openMenu() {
	ui.accounts.menu = ui.accountChoices()
}

// Direct shortcuts and the Accounts menu observe the same disabled states.
func (ui *nativeUI) accountChoices() *accountMenu {
	m := new(accountMenu)
	add := func(kind, title, shortcut string, icon *widget.Icon, reason string) {
		m.items = append(m.items, &menuItem{kind: kind, title: title, shortcut: shortcut, icon: icon, reason: reason})
	}
	add("login", "Sign in", "N", ui.icons.add, "")
	add("import", "Import profile", "I", ui.icons.folder, "")
	add("start-weekly", "Start weekly windows", "P", ui.icons.usage, "")
	if p := ui.selectedAccount(); p != nil {
		m.selection = nativeTitle(p.Provider) + "   /   " + p.Name
		relogin, activate, next, remove, hold := "", "", "", "", ""
		if p.Provider == "codex" {
			relogin = "Unavailable on Windows"
			if !ui.data.SwitchSupported {
				activate = "Unavailable on Windows"
			}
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
				activate = "Check usage first"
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
		add("relogin", "Re-login", "Shift+J", ui.icons.key, relogin)
		add("rename", "Rename", "L", ui.icons.edit, "")
		add("switch", "Activate", "A", ui.icons.activate, activate)
		add("next", "Switch to next", "R", ui.icons.swap, next)
		if p.Enabled {
			add("disable", "Disable", "E", ui.icons.power, "")
		} else {
			add("enable", "Enable", "E", ui.icons.power, "")
		}
		add("hold", "Hold for one hour", "M", ui.icons.hold, hold)
		if p.Provider == "codex" {
			add("clear-bad", "Clear holds and errors", "C", ui.icons.restore, "")
		} else {
			if p.CooldownUntil == nil || !p.CooldownUntil.After(time.Now()) {
				hold = "No hold"
			}
			add("clear-hold", "Clear hold", "C", ui.icons.restore, hold)
		}
		add("remove", "Remove profile", "D", ui.icons.remove, remove)
	}
	return m
}

func accountShortcut(gtx layout.Context, shortcut string) bool {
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
	if ui.accounts.outside.Clicked(gtx) || pressed(gtx, key.NameEscape, 0) || pressed(gtx, key.NameF2, 0) {
		ui.accounts.menu = nil
		return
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
			if item.kind == "start-weekly" {
				ui.accounts.menu = nil
				ui.openAccount(item.kind)
			} else {
				ui.openAccount(item.kind)
			}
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
		for {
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
			if item.kind == "start-weekly" {
				ui.accounts.menu = nil
				ui.openAccount(item.kind)
			} else {
				ui.openAccount(item.kind)
			}
			return
		}
	}
}
