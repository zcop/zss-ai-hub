package tui

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/proxy"
)

type loginStep byte

const (
	reloginChoice loginStep = iota
	addProviderChoice
	addHistoryChoice
	addName
	addImportPath
	addChoice
)

// Pin the identity, even if another manager renames the selected account
// while the user decides how to sign in.
type loginDialog struct {
	id, name, provider string
	shared             bool
	step               loginStep
	choice             int
	method             byte
	importOnly         bool
	path               string
	hint               string
}

func (d *dashboard) loginKey(key byte) {
	if d.login == nil {
		p, ok := d.selected()
		switch {
		case !ok:
			d.message = "Select a profile first."
		case p.Provider != "" && p.Provider != "codex" && p.Provider != agyID:
			d.message = "Re-login unavailable for this provider."
		case p.AuthMode == "apikey":
			d.message = "Re-login requires a saved ChatGPT account."
		default:
			d.login = &loginDialog{id: p.ID, name: p.Name, provider: p.Provider}
		}
		return
	}
	r := d.login
	if key == 27 || r.step != addName && r.step != addImportPath && (key == 'q' || key == 'Q') {
		switch {
		case r.importOnly:
			d.message = "Import canceled."
		case r.step == reloginChoice:
			d.message = "Re-login canceled."
		default:
			d.message = "Add profile canceled."
		}
		d.login = nil
		return
	}
	if r.step == addProviderChoice || r.step == addHistoryChoice {
		r.choose(key)
		return
	}
	if r.step == addName {
		d.nameKey(key)
		return
	}
	if r.step == addImportPath {
		r.importPathKey(key)
		return
	}
	switch key {
	case keyLeft, keyRight, '\t', keyBackTab:
		r.choice = 1 - r.choice
	case '\r', '\n', ' ':
		if r.provider == agyID {
			r.method = "BP"[r.choice]
		} else {
			r.method = "BD"[r.choice]
		}
	case 'b', 'B':
		r.method = 'B'
	case 'd', 'D':
		if r.provider != agyID {
			r.method = 'D'
		}
	case 'p', 'P':
		if r.provider == agyID {
			r.method = 'P'
		}
	}
}

func (d *dashboard) loginView() string {
	r := d.login
	if r.step == addName {
		return d.addNameView()
	}
	if r.step == addImportPath {
		label := "Enter or paste the saved .gemini folder.\nExample  ~/.gemini    Ctrl+U clear"
		if r.hint != "" {
			label += "\n" + r.hint
		}
		return d.prompt("AGY / Import login", label, r.path)
	}
	const hint = "Tab select   Enter confirm   Esc cancel"
	if r.step == addProviderChoice {
		title := "Sign in / Select provider"
		if r.importOnly {
			title = "Import / Select provider"
		}
		return d.dialog(title, []string{"Choose the provider for the new profile."}, []string{"OpenAI Codex", "Google Antigravity"}, r.choice, hint)
	}
	if r.step == addHistoryChoice {
		body := []string{"Private starts with empty history.", "Shared lets this profile read and write all native AGY conversations."}
		return d.dialog("AGY / Conversation history", body, []string{"Private", "Shared"}, r.choice, hint)
	}
	title := "Sign in to " + r.name
	if r.provider == agyID {
		body := []string{"Over SSH, choose Paste code and follow the AGY prompt."}
		if r.step == reloginChoice {
			title = "Re-login to " + r.name
			body = append([]string{"Use the same Google account."}, body...)
		}
		return d.dialog("AGY / "+title, body, []string{"Browser", "Paste code"}, r.choice, hint)
	}
	var body []string
	if r.step == reloginChoice {
		title = "Re-login to " + r.name
		body = append(body, "Use the same ChatGPT user and workspace.")
	}
	body = append(body, "Browser sign-in lets you paste the callback URL over SSH.")
	return d.dialog(title, body, []string{"Browser", "Device code"}, r.choice, "Tab select   Enter confirm   Esc cancel")
}

func (d *dashboard) loginMouse(event mouseEvent) operation {
	switch hit := d.dialogHit(event); hit {
	case -2:
		d.loginKey(27)
	case 0, 1:
		if d.login.step != addName && d.login.step != addImportPath {
			d.login.choice = hit
			d.loginKey('\r')
		}
	}
	return nil
}

func (d *dashboard) runLogin(ctx context.Context, m *manager.Manager, terminal manager.Terminal) string {
	r := d.login
	if r.provider == agyID {
		return d.runAGYLogin(ctx, m, terminal)
	}
	if r.step == addChoice {
		return d.addProfile(ctx, m, terminal)
	}
	err := m.ReloginByID(ctx, r.id, r.method == 'D', terminal)
	switch {
	case err == nil:
		return "Re-login complete. Press U for a fresh usage check."
	case errors.Is(err, manager.ErrRenewedRestartFailed):
		return "Login saved. Codex daemon restart failed. Use zai status codex."
	case errors.Is(err, context.Canceled):
		return "Re-login canceled."
	case errors.Is(err, manager.ErrRenewalBlocked):
		return "Cannot pause Codex. Finish turns and check zai status codex."
	case errors.Is(err, manager.ErrSignInRouteChanged):
		return "Proxy route changed. Verify the route and retry re-login."
	case errors.Is(err, proxy.ErrNativeProxyTLS):
		return "HTTPS proxy sign-in requires the pinned IP in its URL and certificate."
	case errors.Is(err, proxy.ErrProxyUnavailable):
		return "Assigned proxy unavailable. Check it in Proxy Manager."
	case errors.Is(err, manager.ErrProfileBusy):
		return "Profile busy. Wait for the current check to finish."
	case errors.Is(err, manager.ErrProfileUnavailable):
		return "The selected profile is no longer available."
	default:
		return "Re-login failed. Verify the saved account and workspace."
	}
}
