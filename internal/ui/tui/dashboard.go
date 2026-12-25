// Package tui provides a terminal dashboard over the shared account manager.
package tui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/relay"
)

// Run opens the dashboard without an application startup notice.
func Run(ctx context.Context, m *manager.Manager, terminal manager.Terminal) error {
	return RunWithNotice(ctx, m, terminal, "")
}

type dashboard struct {
	serviceInfo
	agyPreview                manager.SwitchPreview
	agyNext, modelsRequest    string
	agy                       *manager.Manager
	dialogLayout              dialogLayout
	frameTime                 time.Time
	storage                   string
	reloadRequested           bool
	proxyRequest              *proxyRequest
	rows, all                 []manager.Profile
	cursor, order             int
	reverse, selectionLost    bool
	focusID, hiddenID, query  string
	policy                    *manager.SwitchPolicy
	preview                   manager.SwitchPreview
	candidateID               string
	eligibleIDs               map[string]bool
	monitor                   string
	monitorFailed             bool
	monitorWatch              bool
	monitorForeground         bool
	foreground                *foregroundControl
	relay                     relay.State
	autoStart, startupChecked bool
	features                  *manager.Features
	catalogRoot, workingHome  string
	serviceRequest            *serviceUpdate
	redraw                    int
	switchingID               string

	cols, height       int
	color              bool
	page               int
	hideDetails, extra bool
	panel              panel
	editor             *policyEditor
	login              *loginDialog
	filterDraft        *string

	startupNotice  string
	message        string
	busy           bool
	started        time.Time
	emailRequest   string
	historyRequest *historyResult
	refillRequest  *refillRequest
}

func (d *dashboard) load(snapshot manager.DashboardSnapshot) {
	if !d.busy && d.switchingID != "" {
		for _, p := range snapshot.Profiles {
			if p.ID == d.switchingID && p.Active {
				d.focusID = p.ID
				break
			}
		}
		d.switchingID = ""
	}
	d.preview, d.candidateID = snapshot.Preview, snapshot.CandidateID
	d.autoStart = snapshot.AutoStart
	d.eligibleIDs = snapshot.EligibleIDs
	d.policy = &d.preview.Policy
	d.update(snapshot.Profiles)
}

func (d *dashboard) quit(key byte) bool {
	return key == 3
}

type operation func(context.Context, *manager.Manager) string

// Never forward provider errors or raw OS error messages into the terminal.
func switchHint(err error) string {
	switch {
	case errors.Is(err, manager.ErrUnregisteredLogin):
		return "I to import the current Codex login first."
	case errors.Is(err, manager.ErrSwitchBlocked):
		return "Switch blocked. Finish Codex turns and retry."
	case errors.Is(err, manager.ErrSwitchRestartFailed):
		return "Login switched. Restart the Codex daemon."
	case errors.Is(err, manager.ErrCandidateChanged):
		return "Next profile changed. Review the list and retry."
	}
	return ""
}

func (d *dashboard) action(key byte) operation {
	switch {
	case d.login != nil:
		d.loginKey(key)
		return nil
	case d.editor != nil:
		return d.policyKey(key)
	case d.filterDraft != nil:
		d.filterKey(key)
		return nil
	case d.panel.kind == menuFeatures:
		return d.featureKey(key)
	case d.panel.kind == panelProxies:
		return d.proxyKey(key)
	case d.panel.kind == panelRename && key != 27:
		return d.renameKey(key)
	case d.panel.kind == panelInterval:
		return d.intervalKey(key)
	case d.panel.kind == panelConfirm:
		return d.confirmKey(key)
	case d.panel.kind == panelRefill:
		return d.refillKey(key)
	case d.panel.kind == panelExit:
		return d.exitKey(key)
	case len(menus[d.panel.kind]) > 0:
		var dispatch bool
		key, dispatch = d.menuKey(key)
		if !dispatch {
			return nil
		}
	case d.panel.kind != 0:
		d.panelKey(key)
		return nil
	}
	switch key {
	case keyF1, keyF2, keyF3, keyF4, keyF5, keyF6, '\t', keyBackTab:
		d.menu(key)
		return nil
	case 'k', 'j', keyUp, keyDown, keyHome, keyEnd, keyPageUp, keyPageDown, 's', 'S', '-':
		d.navigate(key)
		return nil
	case 6:
		query := d.query
		d.filterDraft = &query
		return nil
	case 4:
		return d.minimize()
	case 'Q', 'q', 27:
		if key == 27 && d.query != "" {
			d.applyFilter("")
		} else if key != 27 {
			d.panel = panel{kind: panelExit}
		}
		return nil
	case 7:
		d.applyFilter("")
		return nil
	case 't', 'T':
		d.redraw = (d.redraw + 1) % len(redrawIntervals)
		if !d.busy {
			d.message = "Local redraw every " + redrawIntervals[d.redraw].String() + ". Live checks unchanged."
		}
		return nil
	case '+', '=':
		if tableLayout(d.cols-1, true).extra == 0 && tableLayout(d.cols-1, false).extra == 0 {
			if !d.busy {
				d.message = "Widen the terminal for extra columns."
			}
			return nil
		}
		d.extra = !d.extra
		d.ensureVisibleSort()
		return nil
	case '.', 20, keyRight, keyLeft:
		if key == keyLeft || key == keyRight {
			d.changePage(key)
			d.hideDetails = false
		} else if d.height >= detailsHeight {
			d.hideDetails = !d.hideDetails
		}
		if d.height < detailsHeight {
			d.openDetails(panelDetails)
		}
		return nil
	case '!', 'v', 'V':
		kind := panelChecks
		if key != '!' {
			kind = panelQuota
		}
		d.openDetails(kind)
		return nil
	case '?':
		d.panel = panel{kind: panelPreview}
		return nil
	case startWeekly:
		return d.confirmWeeklyStart()
	case '2':
		return d.serviceMenuAction('2')
	case 'h', 'H':
		d.panel = panel{kind: panelPaths}
		return nil
	case '/':
		d.panel = panel{kind: panelLaunchHelp}
		return nil
	case 'p', 'P':
		return d.openProxies()
	}
	if d.busy {
		return nil
	}
	switch key {
	case 12: // Ctrl+L
		p, _ := d.selected()
		return d.profileAction(p.Provider, d.showHistory())
	case '#':
		if p, ok := d.selected(); ok {
			return d.showModels(p)
		}
		d.message = "Select a profile first."
	case '8', '7', '9', '0', 'X', '3', '4', '5':
		return d.serviceMenuAction(key)
	case 'x':
		return d.serviceMenuAction('X')
	case 2, 23, 24: // Ctrl+B, Ctrl+W, Ctrl+X
		d.confirmAction(map[byte]byte{2: '1', 23: 'W', 24: '0'}[key])
	case 'e', 'E':
		d.confirmAction('B')
	case setPriority, clearPriority:
		p, ok := d.selected()
		if !ok {
			d.message = "Select a profile first."
			return nil
		}
		return d.updateProfile(key, p.ID, p.Provider)
	case 'm', 'M', 'd', 'D':
		d.confirmAction(key)
	case 'c', 'C':
		d.confirmAction(clearBad)
	case 15: // Ctrl+O
		d.confirmAction('C')
	case 'f', 'F':
		return d.policyKey(key)
	case 'w', 'W':
		return d.openPolicySetting(editMode)
	case 'b', 'B':
		return d.openPolicySetting(editQuotaPause)
	case 'o', 'O':
		return d.openPolicySetting(editDaemonPolicy)
	case 'z', 'Z':
		return d.openPolicySetting(editAdvancedPolicy)
	case '1':
		return d.openPolicySetting(editPreset)
	case 'g', 'G':
		d.editFeatures()
	case '6':
		return d.updateWorkingSettings(captureWorking)
	case 'y', 'Y':
		return d.updateWorkingSettings(acknowledgeRestart)
	case 'i', 'I':
		d.login = &loginDialog{step: addProviderChoice, importOnly: true}
	case 'n', 'N':
		d.login = &loginDialog{step: addProviderChoice}
	case 'J':
		d.loginKey(key)
	case 'r', 'R':
		if p, ok := d.selected(); ok && p.Provider == agyID {
			if d.agyNext == "" {
				d.message = "No AGY standby. Press U to check usage."
				return nil
			}
			return d.profileAction(agyID, d.activate(d.agyNext, d.agyPreview.Candidate, true))
		}
		if d.candidateID == "" {
			d.message = "No eligible standby. K checks a profile."
			return nil
		}
		return d.activate(d.candidateID, d.preview.Candidate, true)
	case 5, 'l', 'L', 'u', 'U', 'K', 16, 'a', 'A', keyRefill, '\r', '\n':
		p, ok := d.selected()
		if !ok {
			d.message = "Select a profile first."
			return nil
		}
		switch {
		case key == 'l' || key == 'L':
			d.panel = panel{kind: panelRename, provider: p.Provider, id: p.ID, name: p.Name, text: p.Name}
		case key == 16:
			d.panel = panel{kind: panelInterval, provider: p.Provider, id: p.ID, name: p.Name}
		case p.Provider == agyID:
			switch key {
			case 5:
				return d.profileAction(agyID, d.showEmail(p))
			case 'U', 'u', 'K':
				if !p.Enabled {
					d.message = "Disabled profile. Press E to enable."
					return nil
				}
				return d.profileAction(agyID, d.refresh(p, key == 'K'))
			case 'A', 'a', '\r', '\n':
				if !p.Enabled {
					d.message = "Disabled profile. Press E to enable."
				} else if p.Active {
					d.message = "This AGY profile is active."
				} else {
					return d.activateAGY(p)
				}
			default:
				d.message = "This action is unavailable for AGY profiles."
			}
		case key == 5:
			return d.showEmail(p)
		case !p.Enabled:
			d.message = "Disabled profile. Press E to enable."
		case key == keyRefill:
			if p.Status != "saved" || p.AuthMode != "chatgpt" {
				d.message = "Refill requires a saved ChatGPT login."
				return nil
			}
			return d.startRefill(p, "")
		case key == 'u' || key == 'U' || key == 'K':
			return d.refresh(p, key == 'K')
		case p.Active:
			d.message = "This profile is already marked active."
		case p.Status == "saved" && p.Health == "unsupported":
			d.message = "Usage unsupported. Run zai switch codex " + p.Name
		case p.Status != "saved" || p.Health != "ready":
			d.message = "Cannot switch - " + status(p, time.Now()) + ". K checks status."
		default:
			return d.activate(p.ID, p.Name, false)
		}
	}
	return nil
}

func (d *dashboard) confirmWeeklyStart() operation {
	if p, ok := d.selected(); ok && p.Provider == agyID {
		d.message = "Weekly window pings are only available for Codex."
		return nil
	}
	d.panel = panel{kind: panelConfirm, action: startWeekly}
	return nil
}

func (d *dashboard) refresh(p manager.Profile, checkOnly bool) operation {
	d.busy, d.message = true, "Checking usage for "+middle(p.Name, 24)
	return func(ctx context.Context, m *manager.Manager) string {
		check := m.RefreshUsageByID
		if checkOnly {
			check = m.CheckUsageByID
		}
		updated, err := check(ctx, p.ID)
		if hint := switchHint(err); hint != "" {
			return hint
		}
		switch {
		case errors.Is(err, manager.ErrProfileBusy):
			return "A check is already running for " + p.Name
		case errors.Is(err, manager.ErrProfileUnavailable), errors.Is(err, manager.ErrUsageDiscarded):
			return "Profile changed. Refresh discarded."
		case err != nil:
			return "Refresh failed for " + p.Name
		}
		result := fmt.Sprintf("Checked %s - %s", middle(updated.Name, 24), status(updated, time.Now()))
		if updated.Health != "ready" && updated.Health != "depleted" {
			result += "  ! details"
		}
		return result
	}
}

func (d *dashboard) activate(id, name string, next bool) operation {
	d.busy, d.message = true, "Switching to "+middle(name, 24)
	if next {
		d.switchingID = id
	}
	return func(ctx context.Context, m *manager.Manager) string {
		var updated manager.Profile
		var err error
		if next {
			updated, err = m.SwitchExpected(ctx, id)
		} else {
			updated, err = m.SwitchReady(ctx, id)
		}
		if hint := switchHint(err); hint != "" {
			return hint
		}
		if errors.Is(err, manager.ErrProfileBusy) {
			return "Wait for the current usage check to finish."
		}
		if err != nil {
			return "Switch failed. Check the profile with U."
		}
		if updated.Provider == agyID {
			return "Active for AGY workers - " + updated.Name
		}
		if m.RelayActive() {
			return "Active for relay sessions - " + updated.Name
		}
		return "Active in the shared Codex home - " + updated.Name
	}
}

// complete returns true only after a requested service action has succeeded
// and the dashboard can safely return to the shell.
func (d *dashboard) complete(result string) bool {
	d.busy = false
	if d.editor != nil && d.editor.preset != nil {
		d.editor.preset.finishPreview(result)
		return false
	}
	if d.proxyRequest != nil {
		d.finishProxy(result)
		return false
	}
	if d.refillRequest != nil {
		d.finishRefill(result)
		return false
	}
	if update := d.serviceRequest; update != nil {
		d.serviceRequest = nil
		d.applyServiceUpdate(update)
		d.message = result
		if update.autoStart != nil {
			d.autoStart = *update.autoStart
		}
		if update.state.Relay.Status != "" {
			d.relay = update.state.Relay
		}
		if update.state.Monitor.Status != "" {
			d.setMonitor(update.state.Monitor)
		}
		return update.close
	}
	if d.historyRequest != nil {
		if d.panel.kind == panelHistory {
			d.panel.history, d.panel.text = d.historyRequest.events, result
		}
		d.historyRequest, d.message = nil, ""
		return false
	}
	if d.modelsRequest != "" {
		if d.panel.kind == panelModels && d.panel.id == d.modelsRequest {
			d.panel.text = result
		}
		d.modelsRequest, d.message = "", ""
		return false
	}
	if d.emailRequest != "" {
		// A delayed identity lookup must never leak into a footer or another panel.
		if d.panel.kind == panelEmail && d.panel.id == d.emailRequest {
			d.panel.text = result
		}
		d.emailRequest, d.message = "", ""
		return false
	}
	d.message = result
	return false
}
