package desktop

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/widget"
)

type accountControls struct {
	login, importLogin, outside widget.Clickable
	menu                        *accountMenu
	dialog                      *profileDialog
	notice, weekly              string
	noticeUntil                 time.Time
	owner                       uintptr
	pick, pickTool              func(uintptr, bool) (string, error)
}

type profileDialog struct {
	panel                              *managementPanel
	paths                              providerPaths
	kind, provider, method             string
	target                             profileRef
	targetName                         string
	targetActive                       bool
	shared                             bool
	name, path                         widget.Editor
	err                                string
	close, back, cancel, apply, browse widget.Clickable
	providers                          [2]widget.Clickable
	options                            [3]widget.Clickable
	history                            [2]widget.Clickable
	body                               widget.Clickable
	initialFocus                       bool
	cancelRun                          context.CancelFunc
	picking                            chan pickedPath
}

type pickedPath struct {
	path string
	err  error
}

func (d *profileDialog) targetPresent(s nativeWindowSnapshot) bool {
	for i := range s.Accounts {
		if s.Accounts[i].ref() == d.target {
			return true
		}
	}
	return false
}

func (d *profileDialog) adding() bool          { return d.kind == "login" || d.kind == "import" }
func (d *profileDialog) choosesProvider() bool { return d.adding() || d.kind == "provider-path" }
func (d *profileDialog) optionalName() bool {
	return d.kind == "login" && d.provider == "antigravity"
}
func (d *profileDialog) needsName() bool {
	return d.adding() || d.kind == "rename" || d.kind == "remove"
}
func (d *profileDialog) needsPath() bool {
	return d.kind == "import" && d.method != "current" || d.kind == "provider-path" && d.method == "manual"
}
func (d *profileDialog) hasHistory() bool { return d.adding() && d.provider == "antigravity" }

func (ui *nativeUI) openAccount(kind string) {
	if ui.busy != "" {
		return
	}
	ui.accounts.menu = nil
	ui.accounts.notice = ""
	ui.accounts.weekly = ""
	if kind == "set-priority" || kind == "clear-priority" || kind == "check" {
		p := ui.selectedAccount()
		if p == nil {
			return
		}
		if kind == "check" {
			if p.Enabled {
				ui.start(action{Action: kind, ID: p.ID, Provider: p.Provider})
			}
		} else {
			ui.submitAccount(accountRequest{kind: kind, provider: p.Provider, id: p.ID})
		}
		return
	}
	d := &profileDialog{kind: kind, initialFocus: true}
	d.name.SingleLine, d.name.Submit = true, true
	d.path.SingleLine, d.path.Submit = true, true
	if kind == "start-weekly" {
		// This is a global Codex action. Keep it in the same confirmation
		// surface as other account operations without binding it to a row.
		d.provider = "codex"
		ui.accounts.dialog = d
		return
	}
	if kind == "provider-path" {
		d.paths = ui.paths
	}
	if !d.choosesProvider() {
		p := ui.selectedAccount()
		if p == nil {
			return
		}
		if kind == "next" {
			p = ui.data.nextFor(p.Provider)
			if p == nil {
				return
			}
		}
		d.target, d.targetName = p.ref(), p.Name
		d.targetActive = p.Active
		d.chooseProvider(p.Provider)
		if kind == "rename" {
			d.name.SetText(p.Name)
			d.name.SetCaret(len(p.Name), 0)
		}
	}
	ui.accounts.dialog = d
}

func (d *profileDialog) chooseProvider(provider string) {
	d.provider, d.err, d.shared = provider, "", false
	d.initialFocus = true
	d.path.SetText("")
	switch d.kind {
	case "provider-path":
		d.method = "manual"
		d.path.SetText(d.paths[provider].Path)
		d.path.SetCaret(d.path.Len(), 0)
	case "import":
		d.method = "current"
		if provider == "antigravity" {
			d.method = "home"
		}
	case "login", "relogin":
		d.method = "browser"
	}
}

type formOption struct{ value, title string }

func (d *profileDialog) optionsForMethod() []formOption {
	switch d.kind {
	case "provider-path":
		return []formOption{{"manual", "Choose file"}, {"auto", "Auto-detect"}}
	case "login", "relogin":
		if d.provider == "antigravity" {
			return []formOption{{"browser", "Browser"}, {"paste", "Paste code"}}
		}
		return []formOption{{"browser", "Browser"}, {"device", "Device code"}}
	case "import":
		if d.provider == "codex" {
			return []formOption{{"current", "Current login"}, {"home", "Codex folder"}, {"file", "Backup file"}}
		}
	}
	return nil
}

func (d *profileDialog) request(s nativeWindowSnapshot) (accountRequest, string) {
	a := accountRequest{kind: d.kind, provider: d.provider, id: d.target.id, method: d.method,
		name: d.name.Text(), path: strings.TrimSpace(d.path.Text()), shared: d.shared, switchSupported: s.SwitchSupported}
	if d.target.id != "" && !d.targetPresent(s) {
		return a, "This profile is no longer available. Refresh the catalog."
	}
	if d.kind == "remove" {
		if a.name != d.targetName {
			return a, "Type the selected profile name exactly to confirm removal."
		}
	} else if d.needsName() {
		if d.optionalName() && strings.TrimSpace(a.name) == "" {
			a.name = ""
		} else if a.name == "" {
			return a, "Enter a profile name."
		} else if !validName.MatchString(a.name) || strings.Contains(a.name, "..") || strings.HasSuffix(a.name, ".") {
			return a, "Start with a lowercase letter or digit. Use up to 64 lowercase letters, digits, hyphens or underscores, or a valid email."
		} else if d.kind == "rename" && a.name == d.targetName {
			return a, "Choose a different name."
		} else {
			for _, p := range s.Accounts {
				if p.Provider == a.provider && p.Name == a.name {
					return a, "This provider already has a profile with that name."
				}
			}
		}
	}
	if d.needsPath() {
		if !filepath.IsAbs(a.path) {
			return a, "Choose a file or folder, or enter its full path."
		}
		if d.kind == "import" && a.provider == "antigravity" && filepath.Base(filepath.Clean(a.path)) != ".gemini" {
			return a, "Choose the .gemini folder itself."
		}
	}
	return a, ""
}

func (ui *nativeUI) browseForImport(d *profileDialog) {
	pick := ui.accounts.pick
	if d.kind == "provider-path" {
		pick = ui.accounts.pickTool
	}
	if pick == nil {
		d.err = "Enter the full path in the field."
		return
	}
	results := make(chan pickedPath, 1)
	d.picking = results
	owner, folder := ui.accounts.owner, d.method == "home"
	go func() {
		path, err := pick(owner, folder)
		results <- pickedPath{path, err}
		if ui.ctx.Err() == nil && ui.invalidate != nil {
			ui.invalidate()
		}
	}()
}

func pressed(gtx layout.Context, name key.Name, mods key.Modifiers) bool {
	for {
		ev, ok := gtx.Event(key.Filter{Name: name, Required: mods})
		if !ok {
			return false
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			return true
		}
	}
}

func (ui *nativeUI) accountInput(gtx layout.Context) bool {
	c := &ui.accounts
	if c.dialog != nil {
		if c.dialog.panel != nil {
			ui.panelInput(gtx, c.dialog)
			return true
		}
		ui.dialogInput(gtx, c.dialog)
		return true
	}
	if ui.tabInput(gtx) {
		return true
	}
	if c.menu != nil {
		ui.menuInput(gtx, c.menu)
		return true
	}
	if ui.busy != "" {
		return false
	}
	keyboard := !gtx.Focused(&ui.filter)
	switch {
	case c.login.Clicked(gtx) || keyboard && pressed(gtx, "N", 0):
		ui.openAccount("login")
	case c.importLogin.Clicked(gtx) || keyboard && pressed(gtx, "I", 0):
		ui.openAccount("import")
	default:
		return keyboard && ui.profileShortcut(gtx)
	}
	return true
}

func (ui *nativeUI) dialogInput(gtx layout.Context, d *profileDialog) {
	if d.picking != nil {
		select {
		case result := <-d.picking:
			d.picking = nil
			if result.err != nil {
				d.err = "Could not open the picker. Enter the full path."
			}
			if result.path != "" {
				d.path.SetText(result.path)
				d.path.SetCaret(d.path.Len(), d.path.Len())
				d.err = ""
			}
		default:
		}
		return
	}
	cancel := d.cancel.Clicked(gtx) || d.close.Clicked(gtx) || pressed(gtx, key.NameEscape, 0)
	if ui.busy != "" {
		if cancel && d.cancelRun != nil && d.kind == "start-weekly" {
			d.cancelRun()
			ui.busy = "Stopping weekly starts…"
		} else if cancel && d.cancelRun != nil && (d.kind == "login" || d.kind == "relogin") {
			d.cancelRun()
			ui.busy = "Canceling sign-in…"
		}
		return
	}
	if cancel {
		ui.accounts.dialog = nil
		return
	}
	d.focus(gtx)
	if d.provider == "" {
		switch {
		case d.providers[0].Clicked(gtx) || pressed(gtx, "C", 0):
			d.chooseProvider("codex")
		case d.providers[1].Clicked(gtx) || pressed(gtx, "A", 0):
			d.chooseProvider("antigravity")
		case ui.accounts.outside.Clicked(gtx):
			ui.accounts.dialog = nil
		}
		return
	}
	if d.choosesProvider() && d.back.Clicked(gtx) {
		d.provider = ""
		d.err = ""
		d.initialFocus = true
		return
	}
	submit := d.apply.Clicked(gtx)
	for _, field := range []*widget.Editor{&d.name, &d.path} {
		if field == &d.name && !d.needsName() || field == &d.path && !d.needsPath() {
			continue
		}
		// SetText also queues a ChangeEvent. Only an actual edit should
		// dismiss validation or an error returned from a provider.
		var before string
		if d.err != "" {
			before = field.Text()
		}
		for {
			ev, ok := field.Update(gtx)
			if !ok {
				break
			}
			switch ev.(type) {
			case widget.ChangeEvent:
				if d.err != "" && before != field.Text() {
					d.err = ""
				}
			case widget.SubmitEvent:
				submit = true
			}
		}
	}
	for i, option := range d.optionsForMethod() {
		if d.options[i].Clicked(gtx) && d.method != option.value {
			d.method, d.err = option.value, ""
			if d.kind != "provider-path" {
				d.path.SetText("")
			}
		}
	}
	if d.hasHistory() {
		for i := range d.history {
			if d.history[i].Clicked(gtx) {
				d.shared = i == 1
				d.err = ""
			}
		}
	}
	if d.needsPath() && d.browse.Clicked(gtx) {
		ui.browseForImport(d)
		return
	}
	if submit {
		a, err := d.request(ui.data)
		if err != "" {
			d.err = err
			return
		}
		ui.submitAccount(a)
	}
}
