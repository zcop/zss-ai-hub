package tui

import (
	"context"

	"zss.local/zai/internal/manager"
)

type proxyRouteChoice struct {
	mode     string
	endpoint *manager.ProxyEndpoint
}

type proxyRouting struct {
	newProfiles bool
	profile     manager.ProxyProfile
	choices     []proxyRouteChoice
	cursor      int
	review      bool
}

func proxyRouteLabel(a manager.ProxyAssignment) string {
	if a.Proxy == "" {
		return a.Mode
	}
	return a.Mode + " / " + a.Proxy
}

func proxyRouteStatus(a manager.ProxyAssignment) string {
	switch {
	case a.Mode == "direct":
		return "Direct"
	case a.Mode == "auto-fill" && a.Proxy == "":
		return "Queued"
	case a.Mode == "manual" && a.Proxy == "":
		return "Unassigned"
	case !a.Available:
		if a.Fallback {
			return "Direct fallback"
		}
		return "Unavailable"
	case a.Mode == "dynamic":
		return "Available"
	default:
		return "Assigned"
	}
}

func (d *dashboard) proxyProfilesKey(key byte) operation {
	v := d.panel.proxies
	switch key {
	case 27, 'q', 'Q':
		v.showProfiles = false
		v.resetPage()
		v.button = 4
	case 'r', 'R':
		return d.loadProxies(nil)
	case 'd', 'D':
		v.chooseRoute(true)
	case keyRight, '\t':
		v.button = (v.button + 1) % 3
	case keyLeft, keyBackTab:
		v.button = (v.button + 2) % 3
	case '\r', '\n':
		return d.proxyProfilesKey("CD\x1b"[v.button])
	case 'c', 'C':
		v.chooseRoute(false)
	default:
		if d.moveProxyCursor(key, &v.profile, len(v.profiles)) {
			v.button, v.message = 0, ""
		}
	}
	return nil
}

// Each manual choice refers to the reviewed endpoint, even if a background
// dashboard refresh changes the order of the profile list.
func (v *proxyDialog) chooseRoute(newProfiles bool) {
	if v.defaultMode == "" {
		v.message = "Press R to reload the routing policy."
		return
	}
	r := &proxyRouting{newProfiles: newProfiles}
	current := v.defaultMode
	if !newProfiles {
		if len(v.profiles) == 0 {
			v.message = "Add a profile before assigning a proxy."
			return
		}
		r.profile = v.profiles[v.profile]
		current = r.profile.Mode
	}
	for _, mode := range []string{"direct", "auto-fill", "dynamic"} {
		if mode == current {
			r.cursor = len(r.choices)
		}
		r.choices = append(r.choices, proxyRouteChoice{mode: mode})
	}
	if !newProfiles {
		if current == "manual" && r.profile.Proxy == "" {
			r.cursor = 1 // A lost seat must never preselect direct routing.
		}
		for i := range v.endpoints {
			e := &v.endpoints[i]
			if e.Pool == "dynamic" {
				continue
			}
			if current == "manual" && e.Name == r.profile.Proxy {
				r.cursor = len(r.choices)
			}
			r.choices = append(r.choices, proxyRouteChoice{mode: "manual", endpoint: e})
		}
	}
	v.routing = r
	v.resetPage()
}

func (r *proxyRouting) releasesSeat(choice proxyRouteChoice, v *proxyDialog) bool {
	if r.newProfiles || r.profile.Proxy == "" {
		return false
	}
	if choice.mode == "auto-fill" {
		for _, endpoint := range v.endpoints {
			if endpoint.Name == r.profile.Proxy && endpoint.Pool == "auto-fill" {
				return false
			}
		}
	}
	return choice.endpoint == nil || choice.endpoint.Name != r.profile.Proxy
}

func (v *proxyDialog) closeRouting() {
	v.routing = nil
	v.resetPage()
	if !v.showProfiles {
		v.button = 5
	}
}

func (d *dashboard) proxyRouteKey(key byte) operation {
	v := d.panel.proxies
	r := v.routing
	if key == 27 {
		if r.review {
			r.review = false
			v.resetPage()
		} else {
			v.closeRouting()
		}
		return nil
	}
	if r.review && !v.rendered {
		return nil
	}
	switch key {
	case keyLeft, keyRight, '\t', keyBackTab:
		v.button = 1 - v.button
	case '\r', '\n':
		if v.button == 1 {
			v.closeRouting()
			return nil
		}
		choice := r.choices[r.cursor]
		if r.review {
			return d.commitProxyRoute(r, choice)
		}
		if r.newProfiles && choice.mode == v.defaultMode || !r.newProfiles && choice.mode == r.profile.Mode &&
			(choice.endpoint == nil || choice.endpoint.Name == r.profile.Proxy) {
			v.message = "Already selected. Choose another route."
			return nil
		}
		if e := choice.endpoint; e != nil && e.Members >= e.Seats && e.Name != r.profile.Proxy {
			v.message = "No free seat. Choose another proxy."
			return nil
		}
		r.review, v.rendered, v.message, v.button = true, false, "", 1
		d.panel.scroll = 0
	default:
		if r.review {
			d.scrollDialog(key)
			return nil
		}
		switch key {
		case 'd', 'D':
			r.cursor = 0
		case 'a', 'A':
			r.cursor = 1
		case 'y', 'Y':
			r.cursor = 2
		case 'm', 'M':
			if len(r.choices) <= 3 {
				v.message = "No manual seats in this list."
				return nil
			}
			r.cursor = 3
			for i, choice := range r.choices {
				if choice.endpoint == &v.endpoints[v.index] {
					r.cursor = i
					break
				}
			}
		default:
			if !d.moveProxyCursor(key, &r.cursor, len(r.choices)) {
				return nil
			}
		}
		v.button, v.message = 0, ""
	}
	return nil
}

func (d *dashboard) commitProxyRoute(r *proxyRouting, choice proxyRouteChoice) operation {
	v := d.panel.proxies
	r.review = false
	v.resetPage()
	oldDefault := v.defaultMode
	return d.updateProxies(func(ctx context.Context, m *manager.Manager) (string, error) {
		if r.newProfiles {
			return "New profile default saved.", proxyService(m).ChangeDefault(ctx, oldDefault, choice.mode)
		}
		assignment, err := proxyService(m).ChangeRoute(ctx, r.profile, choice.mode, choice.endpoint)
		if err != nil {
			return "", err
		}
		return "Saved. " + proxyRouteStatus(assignment) + "  " + assignment.Profile, nil
	})
}

func (d *dashboard) proxyRouteMouse(event mouseEvent, button int) operation {
	v := d.panel.proxies
	if button >= 0 {
		v.button = button
		return d.proxyKey('\r')
	}
	if v.routing != nil && v.routing.review {
		return nil
	}
	i, ok := d.proxyHit(event)
	if !ok {
		return nil
	}
	if v.routing != nil && i < len(v.routing.choices) {
		v.routing.cursor = i
	} else if v.routing == nil && i < len(v.profiles) {
		v.profile = i
	}
	v.button, v.message = 0, ""
	return nil
}
