package tui

import (
	"context"

	"zss.local/zai/internal/manager"
)

// Name entry consumes ordinary dashboard shortcuts as text. The manager
// validates the final name and checks reserved names again before saving.
func (d *dashboard) nameKey(key byte) {
	r := d.login
	switch key {
	case '\r', '\n':
		if r.name == "" {
			r.hint = "Enter a profile name."
			return
		}
		for _, profile := range d.catalog() {
			if profile.Provider == r.provider && profile.Name == r.name {
				r.hint = "Name already in use. Choose another name."
				return
			}
		}
		r.step = addChoice
		if r.provider == agyID {
			r.step = addHistoryChoice
			if r.importOnly {
				r.step = addImportPath
			}
		} else if r.importOnly {
			r.method = 'I'
		}
	case 21:
		r.name, r.hint = "", ""
	case 8, 127:
		if len(r.name) > 0 {
			r.name = r.name[:len(r.name)-1]
		}
		r.hint = ""
	case keyUp, keyDown:
		return
	default:
		switch {
		case len(r.name) == 64:
			r.hint = "Maximum length is 64 characters."
		case nameCharacter(key, len(r.name)):
			r.name += string(key)
			r.hint = ""
		default:
			r.hint = "Use lowercase letters, digits, hyphens and underscores."
		}
	}
}

func nameCharacter(key byte, length int) bool {
	return length < 64 && (key >= 'a' && key <= 'z' || key >= '0' && key <= '9' || length > 0 && (key == '-' || key == '_'))
}

func (d *dashboard) addNameView() string {
	r := d.login
	title, label := "Sign In New Codex Profile", "Profile name"
	if r.provider == agyID {
		title = "Sign In New Antigravity Profile"
	}
	if r.importOnly {
		title, label = "Import Current Codex Login", "Save profile as"
		if r.provider == agyID {
			title = "Import Antigravity Login"
		}
	}
	if r.hint != "" {
		label += "\n" + r.hint
	} else if r.importOnly && r.provider == agyID {
		label += "\nZAI copies the login into a private home."
	} else if r.importOnly {
		label += "\nSwitching away saves the login privately."
	} else {
		label += "\nStart with a-z or 0-9. Then a-z, 0-9, - or _."
	}
	return d.prompt(title, label, r.name)
}

func (d *dashboard) addProfile(ctx context.Context, m *manager.Manager, terminal manager.Terminal) string {
	r := d.login
	var p manager.Profile
	var err error
	switch r.method {
	case 'I':
		p, err = m.ImportHome(ctx, r.name, "")
		if err != nil {
			return "Import failed. Check the current Codex login and profiles."
		}
	case 'B', 'D':
		p, err = m.LoginProfile(ctx, r.name, r.method == 'D', terminal)
		if err != nil {
			return "Sign-in failed. Check the profile name and Codex installation."
		}
	default:
		return "Add profile canceled."
	}
	d.focusID = p.ID
	if r.method == 'I' {
		return "Imported " + middle(p.Name, 16) + ". Press U for usage."
	}
	return "Signed in to " + middle(p.Name, 16) + ". Press U for usage."
}
