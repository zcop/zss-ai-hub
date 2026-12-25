package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
)

const (
	panelChecks byte = 0xa0 + iota
	panelQuota
	panelDetails
	panelPreview
	panelRename
	panelEmail
	panelNotice
	panelConfirm
	panelServices
	panelHistory
	panelExit
	panelRefill
	panelInterval
	panelPaths
	panelProxies
	panelLaunchHelp
	panelModels
)

const startWeekly byte = 0xe2

type panel struct {
	provider       string
	kind           byte
	id, text       string
	nextID         string
	offset, scroll int
	features       *featureDraft
	action         byte
	autoStart      bool
	name           string
	history        []manager.SwitchEvent
	refill         *refillPreview
	proxies        *proxyDialog
}

var pages = [...]string{"Health", "Quota", "Credentials"}

var titles = map[byte]string{
	keyF1: "Dashboard shortcuts", keyF2: "Accounts", keyF3: "Quota", keyF4: "Switching and quota", keyF5: "Settings",
	panelChecks: "Usage and health checks", panelQuota: "Quota pools", panelPreview: "Switch preview",
	panelModels: "Available models", panelRename: "Rename profile", panelEmail: "Selected email",
	panelNotice:  "Selection changed",
	panelHistory: "Switch history",
	keyF6:        "Relay and monitor", panelServices: "Relay, Monitor and Codex Services",
	menuManager: "Manager", menuDaemon: "Daemon and proxies", menuDisplay: "Display",

	panelPaths: "Manager paths and credentials", panelProxies: "Proxy manager", panelLaunchHelp: "Relay launch options",
}

// A background update must never redirect a menu action, or turn an
// unfinished name into dashboard commands when a profile disappears.
func (d *dashboard) checkTarget() {
	p, _ := d.selected()
	v := d.panel
	switch {
	case (v.kind == panelConfirm || v.kind == panelRefill || v.kind == panelInterval || v.kind == panelRename) && v.id != "" && v.id == p.ID && v.name != p.Name:
		d.panel = panel{kind: panelNotice, text: "Profile renamed. Review the list again."}
	case v.kind == panelRefill && v.id != "" && v.id == p.ID &&
		(!p.Enabled || p.Status != "saved" || p.AuthMode != "chatgpt"):
		d.panel = panel{kind: panelNotice, text: "Profile unavailable. Review the list again."}
	case d.login != nil && d.login.id != "" && d.login.id != p.ID,
		(v.id != "" || len(menus[v.kind]) != 0) && v.id != p.ID:
		d.login = nil
		if v.proxies != nil {
			v.proxies.clearForm()
		}
		message := "Selection changed. Review the list again."
		if d.selectionLost {
			message = "Profile removed. Select another with Up/Down."
		}
		d.panel = panel{kind: panelNotice, text: message}
	}
}

func (d *dashboard) changePage(key byte) {
	step := 1
	if key == keyLeft {
		step = -1
	}
	d.page = (d.page + step + len(pages)) % len(pages)
}

func (d *dashboard) openDetails(kind byte) {
	p, ok := d.selected()
	if !ok {
		if !d.busy {
			d.message = "Select a profile first."
		}
		return
	}
	d.panel = panel{kind: kind, id: p.ID}
}

func (d *dashboard) showEmail(p manager.Profile) operation {
	d.panel = panel{kind: panelEmail, id: p.ID, text: "Reading local login..."}
	d.busy, d.emailRequest = true, p.ID
	return func(ctx context.Context, m *manager.Manager) string {
		account, err := m.IdentityByID(ctx, p.ID)
		if err != nil {
			return "Cannot verify the selected profile."
		}
		if account.Email == "" {
			return "No email available."
		}
		return account.Email
	}
}

func (d *dashboard) renameKey(key byte) operation {
	v := &d.panel
	switch key {
	case 21:
		v.text = ""
	case 8, 127:
		if len(v.text) > 0 {
			v.text = v.text[:len(v.text)-1]
		}
	case '\r', '\n':
		if v.text == "" {
			return nil
		}
		id, name, provider := v.id, v.text, v.provider
		d.panel = panel{}
		d.busy, d.message = true, "Renaming profile"
		return d.profileAction(provider, func(ctx context.Context, m *manager.Manager) string {
			p, err := m.RenameByID(ctx, id, name)
			if err != nil {
				return "Rename failed. Check the profile and new name."
			}
			return "Renamed profile to " + p.Name
		})
	default:
		if nameCharacter(key, len(v.text)) {
			v.text += string(key)
		}
	}
	return nil
}

func (d *dashboard) panelKey(key byte) {
	v := &d.panel
	switch {
	case v.kind == panelNotice:
		if key == 27 || key == '\r' || key == '\n' {
			d.panel = panel{}
		}
	case key == 27 || key == 'q' || key == 'Q':
		d.panel = panel{}
	case v.kind == panelDetails && (key == keyLeft || key == keyRight):
		d.changePage(key)
		v.scroll = 0
	case v.kind == panelQuota && (key == keyLeft || key == keyRight || key == '\t' || key == keyBackTab):
		v.offset = 1 - v.offset
	case v.kind == panelQuota && (key == 'R' || key == 'r' || v.offset == 1 && (key == '\r' || key == '\n' || key == ' ')):
		d.reloadRequested = true
	case key == '\r' || key == '\n' || key == ' ' || key == '!':
		d.panel = panel{}
	case v.kind == panelHistory:
		d.scrollDialog(key)
		v.offset = v.scroll
	default:
		d.scrollDialog(key)
	}
}

func (d *dashboard) previewLines() []string {
	p, _, _ := d.selectedSwitch()
	selected, _ := d.selected()
	why := map[string]string{
		"no_default":          "No active profile. Activate a ready profile first.",
		"manual_mode":         "Manual mode keeps the current login until you switch.",
		"activation_required": "Activate the current login with zai switch codex <profile> first.",
		"check_running":       "Waiting for a usage check.",
		"no_quota_trigger":    "No automatic switch condition is met.",
		"quota_paused":        "No error rule triggered. Use F4 then B to resume quota rules.",
		"no_standby":          "No eligible standby.",
		"quota":               "Auto mode would switch after a check because quota is low.",
		"worker_quota":        "AGY rejected a request and a fresh check confirmed an empty quota.",
		"pool_quota":          "Auto mode would switch because a quota pool rule was met.",
		"auth_required":       "Auto mode would switch because sign-in is required.",
		"refresh_failures":    "The threshold for consecutive failed checks has been reached.",
	}
	active, next := p.Active, p.Candidate
	if active == "" {
		active = "none"
	}
	if next == "" {
		next = "none"
	}
	rule := fmt.Sprintf("5h threshold %g%%", p.Policy.Threshold)
	if p.Policy.QuotaPaused {
		rule = fmt.Sprintf("Quota rules paused. R uses a %g%% 5h threshold.", p.Policy.Threshold)
	} else if p.Policy.Pools != "" {
		rule = fmt.Sprintf("Pools %s (%s) at %g%%, maximum age %ds", p.Policy.Pools, p.Policy.Match, p.Policy.PoolThreshold, p.Policy.MaxAgeSeconds)
	}
	destination := "Switching replaces the shared Codex login."
	switch d.relay.Status {
	case "running":
		destination = "Switching affects all relay sessions. The shared login stays in place."
		if d.relay.Proxy {
			destination = "Switching applies to clients linked to the HTTP proxy."
		}
	case "unknown", "stopping":
		destination = "Check relay status before switching."
	}
	if selected.Provider == agyID {
		family, threshold := d.agyFamily(), p.Policy.Threshold
		if family == "other" {
			threshold = p.Policy.AlternateThreshold
		}
		why["activation_required"] = "Activate an AGY profile with Enter first."
		why["quota"] = "The selected family is on hold or low on quota."
		why["auth_required"] = "Auto mode would switch because the active profile needs re-login."
		why["verification_required"] = "Auto mode would switch because Google requires account verification."
		destination = "AGY workers use the new profile on their next turn."
		rule = fmt.Sprintf("Selected family %s threshold %g%% (5h or weekly)", agyFamilyLabel(family), threshold)
		switch {
		case p.Policy.QuotaPaused:
			rule = fmt.Sprintf("Quota rules paused. R uses %s at %g%%.", agyFamilyLabel(family), threshold)
		case p.Policy.Pools != "":
			rule = fmt.Sprintf("Family %s. Pools %s at %g%% (5h and weekly), maximum age %ds. %s",
				agyFamilyLabel(family), agyPoolLabels(p.Policy), p.Policy.PoolThreshold, p.Policy.MaxAgeSeconds, agyPoolTrigger(p.Policy))
		case threshold == 0:
			rule = agyFamilyLabel(family) + " threshold " + agyZeroRule
		}
	}
	return []string{
		"Active      " + active, "Next (R)    " + next,
		fmt.Sprintf("Mode %s   Strategy %s", p.Policy.Mode, strategyLabel(p.Policy.Strategy)),
		rule, destination,
		why[p.Reason], "Preview uses saved checks. R rechecks the target before switching.",
	}
}

func (d *dashboard) panelLines(p manager.Profile, now time.Time, width int) []string {
	switch d.panel.kind {
	case panelPreview:
		return d.previewLines()
	case panelServices:
		return d.serviceLines()
	case panelPaths, panelLaunchHelp:
		return d.settingsHelp()
	case panelQuota:
		return poolLines(p, now, width)
	case panelChecks:
		return d.checkLines(p, now, width)
	case panelDetails:
		return d.detailLines(p, now, d.page, width)
	case panelModels:
		return strings.Split(d.panel.text, "\n")
	case panelEmail, panelNotice:
		return []string{d.panel.text}
	}
	return nil
}

func wrapped(lines []string, width int) []string {
	var out []string
	for _, raw := range lines {
		line := clean(raw)
		for len(line) > width {
			end := strings.LastIndexByte(line[:width+1], ' ')
			if end < width/2 {
				end = width
			}
			out = append(out, line[:end])
			line = strings.TrimLeft(line[end:], " ")
		}
		out = append(out, line)
	}
	return out
}
