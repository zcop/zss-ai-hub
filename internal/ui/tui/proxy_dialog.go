package tui

import (
	"context"
	"errors"
	"fmt"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/proxy"
)

type proxyDialog struct {
	endpoints      []manager.ProxyEndpoint
	profiles       []manager.ProxyProfile
	defaultMode    string
	tab            proxyTab
	index, profile int
	editor         *proxyEndpointEditor
	routing        *proxyRouting
	failover       string
	showProfiles   bool
	message        string
	form           *proxyForm
	preview        *manager.ProxyImport
	button         int
	rendered       bool
	first          int
	rowTop         int
}

// Workers publish results through complete. Closing a dialog never delivers
// its preview to a different dialog, even for the same selected profile.
type proxyRequest struct {
	target   *proxyDialog
	overview *manager.ProxyOverview
	policy   *manager.SwitchPolicy
	preview  *manager.ProxyImport
	saved    bool
}

func (d *dashboard) openProxies() operation {
	if d.busy {
		return nil
	}
	p, _ := d.selected()
	d.panel = panel{kind: panelProxies, id: p.ID, proxies: &proxyDialog{tab: proxyTabOverview}}
	return d.loadProxies(nil)
}

func (d *dashboard) loadProxies(save *manager.ProxyImport) operation {
	if save == nil {
		return d.updateProxies(nil)
	}
	return d.updateProxies(func(ctx context.Context, m *manager.Manager) (string, error) {
		return fmt.Sprintf("Added %d.", save.New), proxyService(m).CommitImport(ctx, save)
	})
}

type proxyChange func(context.Context, *manager.Manager) (string, error)

// Only the worker performs catalog operations. A committed change stays
// committed even if a subsequent read fails.
func (d *dashboard) updateProxies(change proxyChange) operation {
	request := &proxyRequest{target: d.panel.proxies}
	d.proxyRequest, d.busy = request, true
	request.target.message = "Reading proxies..."
	if change != nil {
		request.target.message = "Saving..."
	}
	return func(ctx context.Context, m *manager.Manager) string {
		var message string
		if change != nil {
			var err error
			message, err = change(ctx, m)
			if err != nil {
				return proxySaveError(err)
			}
			request.saved = true
		}
		overview, err := proxyService(m).Overview(ctx)
		if err != nil {
			if request.saved {
				return "Saved. Press R to reload."
			}
			return "Cannot read proxies. Press R to retry."
		}
		request.overview = &overview
		if policy, policyErr := m.Policy(); policyErr == nil {
			request.policy = &policy
		}
		return message
	}
}

func proxySaveError(err error) string {
	switch {
	case errors.Is(err, manager.ErrProxyConflict), errors.Is(err, manager.ErrProfileUnavailable):
		return "List changed. Reload and review again."
	case errors.Is(err, manager.ErrProfileBusy):
		return "Wait for the usage check to finish."
	case errors.Is(err, manager.ErrProxyDaemonRunning):
		return "Stop this profile's Codex daemon first."
	case errors.Is(err, manager.ErrProxySeatsFull):
		return "No free seat. Choose another proxy."
	case errors.Is(err, manager.ErrProxySeatsOccupied):
		return "Cannot reduce seats below current use."
	case errors.Is(err, manager.ErrProxyPoolOccupied):
		return "Release assigned seats to change pools."
	}
	return "Could not save. Check the proxy settings."
}

func (d *dashboard) saveProxyEndpoint(expected manager.ProxyEndpoint, pool string, seats, concurrent int, enabled bool) operation {
	return d.updateProxies(func(ctx context.Context, m *manager.Manager) (string, error) {
		return "Proxy settings saved.", proxyService(m).ChangePolicy(ctx, expected, pool, seats, concurrent, enabled)
	})
}

func (d *dashboard) checkProxy() operation {
	v := d.panel.proxies
	if len(v.endpoints) == 0 {
		v.message = "Add a proxy first."
		return nil
	}
	name := v.endpoints[v.index].Name
	return d.updateProxies(func(ctx context.Context, m *manager.Manager) (string, error) {
		_, err := proxyService(m).Check(ctx, name)
		if errors.Is(err, proxy.ErrProxyUnavailable) {
			return "Proxy " + name + " is unreachable.", nil
		}
		if err != nil {
			return "", err
		}
		return "Proxy " + name + " is ready.", nil
	})
}

func (d *dashboard) reviewProxies() operation {
	v := d.panel.proxies
	f := v.form
	if len(f.data) == 0 || f.overflow {
		v.message = "Enter a proxy or list first."
		return nil
	}
	request := &proxyRequest{target: v}
	d.proxyRequest, d.busy = request, true
	v.message = "Reviewing proxies..."
	data := append([]byte(nil), f.data...)
	source, options := f.source, f.options
	return func(ctx context.Context, m *manager.Manager) string {
		defer clear(data)
		var err error
		if source == 'I' {
			request.preview, err = proxyService(m).PreviewFile(ctx, string(data), options)
		} else {
			request.preview, err = proxyService(m).PreviewImport(ctx, data, options)
		}
		switch {
		case err == nil:
			return ""
		case errors.Is(err, manager.ErrProxySingle):
			return "One entry only. Use V for a list."
		case errors.Is(err, manager.ErrProxyFile):
			return "Cannot read file. Check path and permissions."
		case errors.Is(err, manager.ErrProxyListSize):
			return "Limit exceeded. Use up to 1 MiB / 4096 rows."
		case errors.Is(err, manager.ErrProxyListEmpty):
			return "No proxy entries found."
		default:
			return "Could not prepare the proxy list."
		}
	}
}

func (d *dashboard) finishProxy(message string) {
	request := d.proxyRequest
	d.proxyRequest = nil
	v := d.panel.proxies
	if v != request.target {
		if request.saved {
			d.message = message
		}
		return
	}
	if request.saved {
		v.clearForm()
		v.editor, v.routing, v.failover = nil, nil, ""
	}
	if request.policy != nil {
		d.policy = request.policy
	}
	v.message = message
	switch {
	case request.preview != nil:
		v.preview, v.button = request.preview, 1 // Default to cancel.
	case v.form != nil:
		v.preview = nil // An error returns to the editable input.
	case request.overview != nil:
		v.loadOverview(*request.overview, d.panel.id)
	case request.saved:
		v.loadOverview(manager.ProxyOverview{}, "")
	}
	d.panel.scroll, v.rendered = 0, false
}

func (v *proxyDialog) clearForm() {
	if v.form != nil {
		clear(v.form.data)
	}
	v.form, v.preview, v.message = nil, nil, ""
	v.button, v.rendered = 0, false
}

func (d *dashboard) proxyKey(key byte) operation {
	v := d.panel.proxies
	if !d.busy {
		if v.editor == nil && v.routing == nil && v.failover == "" && v.preview == nil && v.form == nil {
			if tab, ok := proxyTabKey(key); ok {
				v.tab, v.showProfiles = tab, false
				v.resetPage()
				return nil
			}
			if v.tab == proxyTabHealth {
				return d.proxyHealthKey(key)
			}
			if v.tab == proxyTabPolicy {
				return d.proxyPolicyKey(key)
			}
			if v.tab == proxyTabRoutes {
				if key == 27 || key == 'q' || key == 'Q' {
					d.panel = panel{}
					return nil
				}
				v.showProfiles = true
			}
		}
		switch {
		case v.editor != nil:
			return d.proxyEndpointKey(key)
		case v.routing != nil:
			return d.proxyRouteKey(key)
		case v.failover != "":
			return d.proxyFailoverKey(key)
		case v.showProfiles:
			return d.proxyProfilesKey(key)
		}
	}
	if key == 27 {
		switch {
		case d.busy || v.form == nil:
			v.clearForm()
			d.panel = panel{}
		case v.preview != nil:
			v.preview, v.message, v.rendered = nil, "", false
		default:
			v.clearForm()
		}
		d.panel.scroll = 0
		return nil
	}
	if d.busy {
		return nil
	}
	if v.preview != nil {
		if !v.rendered {
			return nil
		}
		switch key {
		case keyLeft, keyRight, '\t', keyBackTab:
			v.button = 1 - v.button
		case '\r', '\n':
			if v.button == 1 {
				v.clearForm()
				d.panel.scroll = 0
			} else if v.preview.New == 0 {
				return d.proxyKey(27)
			} else {
				return d.loadProxies(v.preview)
			}
		default:
			d.scrollDialog(key)
		}
		return nil
	}
	if v.form != nil {
		return d.proxyFormKey(key)
	}
	switch key {
	case 'a', 'A', 'i', 'I', 'v', 'V':
		v.form = newProxyForm(key &^ 32)
		v.message, v.rendered, d.panel.scroll = "", false, 0
	case 'e', 'E':
		if len(v.endpoints) == 0 {
			v.message = "Add a proxy first."
			return nil
		}
		v.editor = newProxyEndpointEditor(v.endpoints[v.index])
		d.panel.scroll = 0
		v.resetPage()
	case 'p', 'P':
		v.showProfiles = true
		v.resetPage()
	case 'd', 'D':
		v.chooseRoute(true)
	case 'f', 'F':
		d.openProxyFailover()
	case 'c', 'C':
		return d.checkProxy()
	case 'q', 'Q':
		return d.proxyKey(27)
	case 'r', 'R':
		return d.loadProxies(nil)
	case keyRight, '\t':
		v.button = (v.button + 1) % len(proxyActions)
	case keyLeft, keyBackTab:
		v.button = (v.button + len(proxyActions) - 1) % len(proxyActions)
	case '\r', '\n':
		return d.proxyKey(proxyActions[v.button])
	default:
		if d.moveProxyCursor(key, &v.index, len(v.endpoints)) {
			v.button, v.message = 3, ""
		}
	}
	return nil
}

const proxyActions = "AIVEPDFC"

func (v *proxyDialog) resetPage() {
	v.message, v.rendered, v.button = "", false, 0
}

func (v *proxyDialog) loadOverview(snapshot manager.ProxyOverview, id string) {
	var selected string
	if len(v.endpoints) > 0 {
		selected = v.endpoints[v.index].Name
	}
	if len(v.profiles) > 0 {
		id = v.profiles[v.profile].ID
	}
	v.endpoints, v.profiles, v.defaultMode = snapshot.Endpoints, snapshot.Profiles, snapshot.Default
	v.profile, v.index, v.button = 0, 0, 0
	for i, p := range v.profiles {
		if p.ID == id {
			v.profile = i
			if selected == "" {
				selected = p.Proxy
			}
			break
		}
	}
	if !v.showProfiles && len(v.endpoints) > 0 {
		v.button = 3 // Edit the highlighted proxy.
	}
	for i, e := range v.endpoints {
		if e.Name == selected {
			v.index = i
			break
		}
	}
}

func (d *dashboard) moveProxyCursor(key byte, index *int, count int) bool {
	if count == 0 {
		return false
	}
	switch key {
	case keyUp, 'k':
		*index--
	case keyDown, 'j':
		*index++
	case keyHome:
		*index = 0
	case keyEnd:
		*index = count - 1
	case keyPageUp:
		*index -= max(1, d.dialogLayout.page)
	case keyPageDown:
		*index += max(1, d.dialogLayout.page)
	default:
		return false
	}
	*index = max(0, min(count-1, *index))
	return true
}
