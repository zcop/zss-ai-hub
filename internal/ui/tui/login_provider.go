package tui

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/antigravity/worker"
)

const agyID = "antigravity"

func (r *loginDialog) choose(key byte) {
	switch key {
	case keyLeft, keyRight, keyUp, keyDown, '\t', keyBackTab:
		r.choice = 1 - r.choice
		return
	case '\r', '\n', ' ':
	case 'c', 'C':
		if r.step != addProviderChoice {
			return
		}
		r.choice = 0
	case 'a', 'A':
		if r.step != addProviderChoice {
			return
		}
		r.choice = 1
	default:
		return
	}
	if r.step == addProviderChoice {
		r.provider = "codex"
		if r.choice == 1 {
			r.provider = agyID
		} else if r.importOnly {
			r.name = "work"
		}
		r.step = addName
	} else {
		r.shared = r.choice == 1
		r.step = addChoice
		if r.importOnly {
			r.method = 'I'
		}
	}
	r.choice = 0
}

func (d *dashboard) runAGYLogin(ctx context.Context, m *manager.Manager, t manager.Terminal) string {
	r := d.login
	agy := d.agy
	if r.shared || agy == nil {
		var err error
		agy, err = manager.New(m.Root(), antigravity.Adapter{SharedHistory: r.shared})
		if err != nil {
			return "Cannot open the Antigravity catalog."
		}
		defer agy.Close()
	}
	if r.step == addChoice {
		if r.importOnly {
			p, err := agy.ImportHome(ctx, r.name, r.path)
			if err != nil {
				return "AGY import failed. Check the .gemini login and existing profiles."
			}
			d.focusID = p.ID
			return "Imported AGY / " + middle(p.Name, 24) + ". Enter activates it."
		}
		p, err := agy.LoginProfile(ctx, r.name, r.method == 'P', t)
		if errors.Is(err, antigravity.ErrMissingCLI) {
			return "Install the Antigravity CLI (agy) first."
		}
		if err != nil {
			return "AGY sign-in failed. Check the login and saved profile name."
		}
		d.focusID = p.ID
		return "Signed in to AGY / " + middle(p.Name, 24) + ". Enter activates it."
	}
	err := agy.ReloginByID(ctx, r.id, r.method == 'P', t)
	switch {
	case err == nil:
		return "AGY re-login complete."
	case errors.Is(err, antigravity.ErrMissingCLI):
		return "Install the Antigravity CLI (agy) first."
	case errors.Is(err, worker.ErrSwitchBusy):
		return "AGY is busy. Wait for turns to finish and try again."
	case errors.Is(err, manager.ErrProfileUnavailable):
		return "The selected AGY profile is no longer available."
	default:
		return "AGY re-login failed. Verify the original Google account and login format."
	}
}

// Use the provider captured with the row ID, even if the cursor later moves.
func (d *dashboard) profileAction(provider string, op operation) operation {
	if provider != agyID {
		return op
	}
	agy := d.agy
	return func(ctx context.Context, _ *manager.Manager) string {
		if agy == nil {
			return "Antigravity catalog unavailable."
		}
		return op(ctx, agy)
	}
}

func (d *dashboard) activateAGY(p manager.Profile) operation {
	d.busy, d.message = true, "Activating AGY / "+middle(p.Name, 24)
	return d.profileAction(p.Provider, func(ctx context.Context, m *manager.Manager) string {
		current, err := m.ActivateSavedProfileByID(ctx, p.ID)
		if errors.Is(err, worker.ErrSwitchBusy) {
			return "AGY is busy. Switch after all turns finish."
		}
		if err != nil {
			return "Cannot activate this AGY profile. Check credentials and history."
		}
		return "Active for AGY workers - " + current.Name
	})
}
