package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Native-only options stay out of the browser bridge. A path is a single
// argument and only the provider adapter opens the file or directory.
type accountRequest struct {
	kind, provider, id, name string
	method, path             string
	shared                   bool
	switchSupported          bool
}

func (a accountRequest) interactive() bool { return a.kind == "login" || a.kind == "relogin" }
func (a accountRequest) priorityChange() bool {
	return a.kind == "set-priority" || a.kind == "clear-priority"
}

func (a accountRequest) arguments() []string {
	if a.provider != "codex" && a.provider != "antigravity" {
		return nil
	}
	if a.kind == "provider-path" {
		return a.providerArguments()
	}
	if a.kind == "start-weekly" {
		if !a.switchSupported {
			return nil
		}
		return (action{Action: a.kind, Provider: a.provider}).arguments()
	}
	add := a.kind == "login" || a.kind == "import"
	optionalAGYLogin := a.kind == "login" && a.provider == "antigravity"
	if add {
		if a.id != "" || (a.name != "" || !optionalAGYLogin) && (!validName.MatchString(a.name) || strings.Contains(a.name, "..") || strings.HasSuffix(a.name, ".")) {
			return nil
		}
	} else if !validID.MatchString(a.id) {
		return nil
	}
	agy := a.provider == "antigravity"
	if a.shared && (!agy || !add) {
		return nil
	}
	var args []string
	switch a.kind {
	case "login", "relogin":
		if a.kind == "login" && agy && a.name == "" {
			args = []string{a.kind, a.provider}
		} else {
			ref := a.name
			if a.kind == "relogin" {
				// Windows lacks Codex credential locking.
				if !agy && !a.switchSupported {
					return nil
				}
				ref = "@" + a.id
			}
			args = []string{a.kind, a.provider, ref}
		}
		switch {
		case a.method == "browser":
		case a.method == "device" && !agy:
			args = append(args, "--device-auth")
		case a.method == "paste" && agy:
			args = append(args, "--no-browser")
		default:
			return nil
		}
	case "import":
		args = []string{"import", a.provider, a.name}
		if a.method == "current" && !agy {
			return args
		}
		if !filepath.IsAbs(a.path) || strings.ContainsAny(a.path, "\x00\r\n") {
			return nil
		}
		switch {
		case a.method == "home":
			if agy && filepath.Base(filepath.Clean(a.path)) != ".gemini" {
				return nil
			}
			args = append(args, "--home", a.path)
		case a.method == "file" && !agy:
			args = append(args, "--file", a.path)
		default:
			return nil
		}
	case "remove":
		return []string{"remove", a.provider, "@" + a.id}
	case "set-priority":
		return []string{"enable", a.provider, "@" + a.id, "--priority"}
	case "clear-priority":
		return []string{"disable", a.provider, "@" + a.id, "--priority"}
	case "clear-bad":
		if agy {
			return nil
		}
		return []string{"enable", "codex", "@" + a.id, "--clear-bad"}
	case "switch", "next", "rename", "enable", "disable", "hold", "clear-hold":
		return (action{Action: a.kind, Provider: a.provider, ID: a.id, Name: a.name}).arguments()
	default:
		return nil
	}
	if a.shared {
		args = append(args, "--share-history")
	}
	return args
}

func (a accountRequest) failure(err error) string {
	switch {
	case a.kind == "provider-path" && a.method == "auto":
		return "No working CLI found. Choose its executable manually."
	case a.kind == "provider-path":
		return "Could not verify this CLI. Check the path and run it with --version."
	case a.interactive() && errors.Is(err, context.Canceled):
		return "Sign-in canceled. Try again when you’re ready."
	case a.interactive() && errors.Is(err, context.DeadlineExceeded):
		return "Sign-in timed out. Start a new sign-in."
	case a.interactive() && errors.Is(err, errNoSignInTerminal):
		return "Could not open a sign-in terminal. Launch ZAI Desktop from a terminal and try again."
	case a.interactive() && errors.Is(err, errProfileExists):
		return "That profile name is already in use. Removed profiles still reserve their names — choose another name or restore it."
	case a.interactive() && errors.Is(err, errAccountIneligible):
		return "This Google account is not eligible for Antigravity in its current location."
	case a.kind == "relogin" && a.provider == "codex":
		return "Use the original Codex account and check the assigned network route before retrying."
	case a.kind == "relogin":
		return "Use the original Google account and finish any active turns before retrying."
	case a.kind == "login":
		tool := "Codex"
		if a.provider == "antigravity" {
			tool = "Antigravity (agy)"
		}
		return "Sign-in did not finish. Check that the " + tool + " CLI is installed and try again."
	case a.kind == "import" && a.provider == "antigravity":
		return "Check the .gemini folder for a saved AGY login that hasn’t already been imported."
	case a.kind == "import" && a.method == "file":
		return "Check the backup and your Codex installation. This login may already be saved."
	case a.kind == "import":
		return "Check that the Codex home has a file-based login that hasn’t already been imported."
	case a.kind == "switch" || a.kind == "next":
		return "The profile may no longer be ready. Refresh and sync usage before switching."
	case a.kind == "start-weekly" && errors.Is(err, context.Canceled):
		return "Weekly starts stopped. Some pings may have been sent. Sync usage before retrying."
	case a.kind == "start-weekly":
		return "Could not start weekly windows. Check the Codex installation and try again."
	case a.kind == "check":
		return "Could not sync usage. Check the provider connection and try again."
	case a.kind == "rename":
		return "Try another name. Removed profiles still reserve their names."
	default:
		return "Could not update this profile. Refresh the list and try again."
	}
}

var errNoSignInTerminal = errors.New("sign-in terminal unavailable")
var errProfileExists = errors.New("profile already exists")
var errAccountIneligible = errors.New("account ineligible for Antigravity")

func weeklySummary(raw []byte) (string, error) {
	var report struct {
		Results []struct{ Outcome string }
	}
	invalid := errors.New("Could not verify the weekly results. Refresh and check the profiles.")
	if json.Unmarshal(raw, &report) != nil || report.Results == nil {
		return "", invalid
	}
	if len(report.Results) == 0 {
		return "No profiles needed a weekly start.", nil
	}
	counts := make(map[string]int)
	for _, r := range report.Results {
		switch r.Outcome {
		case "started", "unverified", "skipped", "failed":
			counts[r.Outcome]++
		default:
			return "", invalid
		}
	}
	var parts []string
	for _, outcome := range []string{"started", "unverified", "skipped", "failed"} {
		if n := counts[outcome]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, outcome))
		}
	}
	return "Weekly windows · " + strings.Join(parts, " · "), nil
}

// A successful write and a successful re-read are separate events. Never
// invite a second sign-in because the catalog read after the first one failed.
func (ui *nativeUI) submitAccount(a accountRequest) {
	d := ui.accounts.dialog
	if ui.busy != "" || d == nil && !a.priorityChange() {
		return
	}
	args := a.arguments()
	if args == nil {
		if d != nil {
			d.err = "Check the profile and selected options."
		} else {
			ui.err = "This profile is unavailable."
		}
		return
	}
	run := ui.run
	if a.interactive() {
		if ui.signIn == nil {
			d.err = "Interactive sign-in is unavailable."
			return
		}
		run = ui.signIn
	}
	ctx, cancel := context.WithCancel(ui.ctx)
	if d != nil {
		d.cancelRun = cancel
		d.err = ""
	}
	ui.busy = "Saving changes…"
	if a.kind == "provider-path" {
		ui.busy = "Checking the CLI version…"
	}
	if a.interactive() {
		ui.busy = "Waiting for sign-in…"
	}
	if a.kind == "import" {
		ui.busy = "Importing profile…"
	} else if a.kind == "start-weekly" {
		ui.busy = "Starting weekly windows…"
	}
	ui.err = ""
	ui.poll = nil
	go func() {
		defer cancel()
		update := dashboardUpdate{accountAction: true}
		raw, err := run(ctx, args)
		if err != nil {
			update.err = errors.New(a.failure(err))
		} else if a.kind == "provider-path" {
			update.providerResult(raw, a)
		} else if a.kind == "start-weekly" {
			// A batch can contain both successes and failures. Never prompt
			// for a second quota-consuming run after a malformed response.
			update.weekly, update.err = weeklySummary(raw)
			update.saved = true
		} else {
			var result struct {
				Account struct{ ID, Provider string } `json:"account"`
			}
			if json.Unmarshal(raw, &result) != nil || result.Account.Provider != a.provider ||
				!validID.MatchString(result.Account.ID) || a.id != "" && result.Account.ID != a.id {
				update.err = errors.New("The command finished without a matching profile. Refresh to check the result.")
			} else {
				update.saved = true
				if a.priorityChange() {
					update.priorityNotice = "Priority set"
					if a.kind == "clear-priority" {
						update.priorityNotice = "Priority cleared"
					}
				}
				if a.kind != "remove" {
					update.focus = profileRef{a.provider, result.Account.ID}
				}
				if a.kind == "login" || a.kind == "relogin" || a.kind == "import" {
					update.autoCheck = profileRef{a.provider, result.Account.ID}
				}
			}
		}
		if ui.ctx.Err() == nil {
			data, readErr := ui.readDashboard()
			if readErr == nil {
				update.data = data
			} else if update.saved && update.err == nil {
				update.err = errors.New("Changes saved. Refresh to reload the profile list.")
			}
		}
		ui.sendUpdate(update)
	}()
}

func (ui *nativeUI) sendUpdate(update dashboardUpdate) {
	ui.result <- update
	if ui.ctx.Err() == nil && ui.invalidate != nil {
		ui.invalidate()
	}
}

func (ui *nativeUI) finishAccount(update dashboardUpdate) {
	if update.priorityNotice != "" && update.err == nil {
		ui.accounts.notice = update.priorityNotice
		ui.accounts.noticeUntil = time.Now().Add(4 * time.Second)
		return
	}
	d := ui.accounts.dialog
	if d == nil {
		return
	}
	d.cancelRun = nil
	if update.saved || update.data.Accounts != nil && d.target.id != "" && !d.targetPresent(update.data) {
		ui.accounts.dialog = nil
		if d.kind == "start-weekly" {
			ui.accounts.weekly = update.weekly
			ui.accounts.noticeUntil = time.Now().Add(15 * time.Second)
			return
		}
		if update.saved && update.err == nil {
			ui.accounts.notice = "Changes saved"
			switch d.kind {
			case "provider-path":
				ui.accounts.notice = nativeTitle(d.provider) + " " + ui.paths[d.provider].Version + " verified"
			case "login":
				ui.accounts.notice = "Signed in"
			case "relogin":
				ui.accounts.notice = "Login renewed"
			case "import":
				ui.accounts.notice = "Profile imported"
			case "remove":
				ui.accounts.notice = "Profile removed"
			}
			ui.accounts.noticeUntil = time.Now().Add(4 * time.Second)
		}
		return
	}
	d.err = ui.err
	d.initialFocus = true
	ui.err = ""
}
