package desktop

import (
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// The dialog shows the chosen provider for new profiles. An existing
// profile pins both the provider and ID before the dialog opens.
func (d *profileDialog) title() string {
	switch d.kind {
	case "provider-path":
		return "Providers"
	case "login":
		return "Sign in"
	case "import":
		return "Import profile"
	case "relogin":
		return "Re-login"
	case "switch":
		return "Activate profile"
	case "next":
		return "Switch to next"
	case "rename":
		return "Rename profile"
	case "enable":
		return "Enable profile"
	case "disable":
		return "Disable profile"
	case "hold":
		return "Hold for one hour"
	case "clear-hold":
		return "Clear hold"
	case "clear-bad":
		return "Clear holds and errors"
	case "remove":
		return "Remove profile"
	case "start-weekly":
		return "Start weekly windows"
	}
	return "Accounts"
}

func (d *profileDialog) explanation() string {
	switch d.kind {
	case "provider-path":
		if d.method == "auto" {
			return "Search installed CLIs again. ZAI replaces the saved path only after verifying the new executable."
		}
		if d.provider == "antigravity" {
			return "Choose the agy executable. You can skip this if you only use Codex."
		}
		return "Choose codex. For npm installations, ZAI also locates Node. In Terminal, use type -a codex to find the executable."
	case "login", "relogin":
		how := "Follow the terminal instructions to finish in your browser."
		if d.method == "device" {
			how = "Use the device code shown in the terminal to finish signing in."
		}
		if d.method == "paste" {
			how = "Follow the Antigravity link in the terminal and paste the code there."
		}
		if d.kind == "relogin" {
			if d.provider == "codex" {
				return "Use the original Codex account. If a proxy is assigned, set it in your browser too. " + how
			}
			return "Use the original Google account. " + how
		}
		return how
	case "import":
		if d.provider == "antigravity" {
			return "ZAI copies your saved login into a separate Antigravity profile."
		}
		switch d.method {
		case "current":
			return "ZAI links the current file-based Codex login. You can keep using your existing Codex home."
		case "home":
			return "Choose a Codex home containing auth.json. ZAI links the login in that folder."
		case "file":
			return "Choose an offline auth.json backup. ZAI copies it and verifies it with the installed Codex CLI."
		}
	case "rename":
		return "This changes the display name and keeps the existing profile folder."
	case "switch", "next":
		return "Use this profile for the provider’s next requests. Finish any active turns before switching."
	case "enable":
		return "Include this profile in rotation and scheduled checks again."
	case "disable":
		if d.targetActive {
			return "This clears the active selection and excludes this profile from rotation."
		}
		return "Exclude this profile from rotation and scheduled checks until you enable it again."
	case "hold":
		return "Pause rotation and scheduled usage checks for this profile for one hour."
	case "clear-hold":
		return "Lift the temporary hold. Provider usage limits still apply."
	case "clear-bad":
		return "Clear the manager’s holds and failed-check count. Provider usage limits still apply."
	case "remove":
		return "Remove this profile from the list and free its proxy seat. ZAI keeps the saved login for recovery."
	case "start-weekly":
		return "ZAI sends one ping when two checks show full five-hour and weekly balances and the weekly reset date keeps moving forward. Each ping uses a small amount of quota."
	}
	return ""
}

func (ui *nativeUI) formView(gtx layout.Context) layout.Dimensions {
	d := ui.accounts.dialog
	if d.panel != nil {
		return ui.panelView(gtx, d)
	}
	if d.initialFocus && ui.busy == "" {
		d.initialFocus = false
		var target any = &d.cancel
		switch {
		case d.provider == "":
			target = &d.providers[0]
		case d.kind == "provider-path":
			target = &d.path
		case d.needsName():
			target = &d.name
		case d.kind == "relogin":
			target = &d.options[0]
		}
		gtx.Execute(key.FocusCmd{Tag: target})
		gtx.Execute(op.InvalidateCmd{})
	}
	parts := []layout.FlexChild{layout.Rigid(ui.formTitle)}
	add := func(w layout.Widget) { parts = append(parts, layout.Rigid(w)) }
	if d.provider == "" {
		prompt := "Choose a provider. Its CLI must be installed."
		codex, agy := "Browser or device code", "Browser or paste code"
		if d.kind == "import" {
			prompt = "Choose a provider"
			codex, agy = "Current login, Codex folder or auth.json backup", "Saved .gemini folder"
		}
		if d.kind == "provider-path" {
			prompt = "Choose a CLI to verify or change its path."
			codex, agy = d.paths["codex"].description(), d.paths["antigravity"].description()
		}
		add(ui.label(prompt, 14, ui.muted))
		add(ui.providerChoice(0, "codex", "OpenAI Codex", codex, "C"))
		add(ui.providerChoice(1, "antigravity", "Google Antigravity", agy, "A"))
	} else if ui.busy != "" {
		add(ui.strong(ui.busy, 16, ui.green))
		if d.kind == "login" || d.kind == "relogin" {
			add(ui.paragraph(d.explanation(), ui.muted))
			add(align(layout.E, ui.button(&d.cancel, nil, "Cancel sign-in", false, true)))
		} else if d.kind == "start-weekly" {
			add(align(layout.E, ui.button(&d.cancel, nil, "Stop weekly starts", false, true)))
		}
	} else {
		if d.targetName != "" {
			add(row(10, ui.label("Profile", 13, ui.muted), ui.paragraph(d.targetName, ui.blue)))
		}
		if d.needsName() {
			label, hint := "Profile name", "e.g. work"
			if d.optionalName() {
				label, hint = "Name (optional)", "Uses account email if left blank"
			}
			if d.kind == "remove" {
				label, hint = "Type the profile name to confirm removal", "Profile name"
			}
			if d.kind == "rename" {
				label = "New profile name"
			}
			add(ui.formField(label, &d.name, hint, false))
		}
		if options := d.optionsForMethod(); len(options) > 0 {
			title := "Sign-in method"
			if d.kind == "import" {
				title = "Import from"
			}
			if d.kind == "provider-path" {
				title = d.paths[d.provider].description()
			}
			add(ui.optionGroup(title, options, d.method, d.options[:]))
		}
		if d.needsPath() {
			label, hint := "Codex home", "Folder containing auth.json"
			if d.method == "file" {
				label, hint = "Backup file", "Path to auth.json"
			}
			if d.provider == "antigravity" {
				label, hint = "Antigravity folder", "Path to the saved .gemini folder"
			}
			if d.kind == "provider-path" {
				label, hint = "CLI executable", "Full path to the executable"
			}
			add(ui.formField(label, &d.path, hint, true))
		}
		if d.hasHistory() {
			history := "private"
			if d.shared {
				history = "shared"
			}
			add(ui.optionGroup("Conversation history", []formOption{{"private", "Private"}, {"shared", "Shared"}}, history, d.history[:]))
			if d.shared {
				add(ui.paragraph("This profile can read and write all your Antigravity conversations.", ui.orange))
			}
		}
		add(ui.paragraph(d.explanation(), ui.muted))
		if d.err != "" {
			add(ui.paragraph(d.err, ui.red))
		}
		add(ui.formButtons)
	}
	gap := unit.Dp(14)
	if gtx.Constraints.Max.Y < gtx.Dp(530) {
		gap = 9
	}
	return layout.Flex{Axis: layout.Vertical, Gap: gtx.Dp(gap)}.Layout(gtx, parts...)
}

func (ui *nativeUI) formButtons(gtx layout.Context) layout.Dimensions {
	d := ui.accounts.dialog
	icon := ui.icons.done
	if d.kind == "login" || d.kind == "relogin" {
		icon = ui.icons.key
	}
	if d.kind == "import" {
		icon = ui.icons.folder
	}
	title := d.title()
	if d.kind == "provider-path" {
		title = "Verify and save"
	}
	confirm := ui.button(&d.apply, icon, title, true, true)
	if d.kind == "remove" {
		confirm = func(gtx layout.Context) layout.Dimensions {
			return d.apply.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				semantic.Button.Add(gtx.Ops)
				semantic.LabelOp("Remove profile").Add(gtx.Ops)
				edge := rgb(0x9d4848)
				if d.apply.Hovered() || gtx.Focused(&d.apply) {
					edge = ui.red
				}
				return surface(gtx, rgb(0x422223), edge, 6, padded(12, 7, ui.strong("Remove profile", 13, ui.red)))
			})
		}
	}
	return align(layout.E, row(9, ui.button(&d.cancel, nil, "Cancel", false, true), confirm))(gtx)
}
