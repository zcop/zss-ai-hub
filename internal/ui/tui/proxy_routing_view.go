package tui

import (
	"fmt"

	"zss.local/zai/internal/manager"
)

func (d *dashboard) proxyProfilesView(span int) string {
	v := d.panel.proxies
	width := span - 4
	title := "Proxy manager / Routes"
	summary := "New profiles  " + v.defaultMode
	if v.message != "" {
		summary = v.message
	}
	lines := []string{d.proxyTabs(proxyTabRoutes, width), clipped(summary, width)}
	if len(v.profiles) == 0 {
		lines = append(lines, "No profiles. Set a default for new ones.")
	} else {
		// Leave enough room for the full status even at 51 columns.
		nameWidth := (width - 30) / 2
		proxyWidth := width - 28 - nameWidth
		row := func(name, mode, endpoint, state string) string {
			return fmt.Sprintf("%-*s  %-9s  %-*s  %s", nameWidth, middle(name, nameWidth),
				mode, proxyWidth, middle(endpoint, proxyWidth), state)
		}
		lines = append(lines, d.paint("  "+row("PROFILE", "ROUTE", "PROXY", "STATE"), "1;36"))
		room := min(len(v.profiles), d.height-6)
		first := d.proxyPage(len(v.profiles), room, v.profile, 3)
		for i := first; i < first+room; i++ {
			p := v.profiles[i]
			name := p.Profile
			if p.Active {
				name = "*" + name
			} else if !p.Enabled {
				name = "!" + name
			}
			endpoint := p.Proxy
			if endpoint == "" {
				endpoint = "-"
			}
			lines = append(lines, d.proxyRow(width, row(name, p.Mode, endpoint, proxyRouteStatus(p.ProxyAssignment)), i == v.profile))
		}
		title += fmt.Sprintf("  %d/%d", v.profile+1, len(v.profiles))
	}
	for _, note := range []string{"* active    ! disabled    R reload", "Each profile keeps its own proxy requirement.", "Availability uses the latest proxy check.", "Use tab 3 or C to run a first-hop check."} {
		if len(lines) < d.height-4 {
			lines = append(lines, d.paint(note, "2"))
		}
	}
	return d.proxyModal(title, lines, span, []string{"C Change", "D Default", "Back"}, v.button,
		"Up/Down select  Enter choose  R reload  Esc back")
}

func (v *proxyDialog) routeChoiceText(choice proxyRouteChoice, width int) string {
	e := choice.endpoint
	if e != nil {
		state := fmt.Sprintf("%d/%d seats", e.Members, e.Seats)
		switch {
		case !e.Enabled:
			state = "Off"
		case !e.Available:
			state = "Waiting"
		case e.Members >= e.Seats && e.Name != v.routing.profile.Proxy:
			state = "Full"
		}
		space := width - 13 - len(state)
		if space >= 38 {
			nameWidth := min(20, space-25)
			return fmt.Sprintf("Manual     %-*s  %-*s %s", nameWidth, middle(e.Name, nameWidth),
				space-nameWidth-2, middle(e.URL, space-nameWidth-2), state)
		}
		return fmt.Sprintf("Manual     %-*s %s", space, middle(e.Name, space), state)
	}
	switch choice.mode {
	case "direct":
		return "Direct     Connect without a proxy"
	case "auto-fill":
		free := 0
		for _, endpoint := range v.endpoints {
			if endpoint.Pool == "auto-fill" && endpoint.Enabled {
				free += max(0, endpoint.Seats-endpoint.Members)
			}
		}
		return fmt.Sprintf("Auto-fill  Stable seat  (%d free)", free)
	case "dynamic":
		available := 0
		for _, endpoint := range v.endpoints {
			if endpoint.Pool == "dynamic" && endpoint.Available {
				available++
			}
		}
		return fmt.Sprintf("Dynamic    Per operation  (%d available)", available)
	}
	return ""
}

func (d *dashboard) proxyRouteView(span int) string {
	v := d.panel.proxies
	r := v.routing
	if r.review {
		v.rendered = !d.busy
		return d.proxyRouteReview()
	}
	title, current := "Default for new profiles", v.defaultMode
	if !r.newProfiles {
		title, current = "Route / "+r.profile.Profile, proxyRouteLabel(r.profile.ProxyAssignment)
	}
	width := span - 4
	lines := []string{middle("Current  "+current, width)}
	if v.message != "" {
		lines[0] = d.paint(clipped(v.message, width), "1;33")
	}
	room := min(len(r.choices), d.height-6)
	first := d.proxyPage(len(r.choices), room, r.cursor, 2)
	for i := first; i < first+room; i++ {
		lines = append(lines, d.proxyRow(width, v.routeChoiceText(r.choices[i], width-2), i == r.cursor))
	}
	note := "New profiles only. Existing routes stay."
	if !r.newProfiles {
		if e := r.choices[r.cursor].endpoint; e != nil {
			note = middle("Pool  "+e.Pool+"   "+e.URL, width)
		} else if len(r.choices) > 3 {
			note = "M jumps to a named proxy."
		} else {
			note = "Manual needs a manual or auto-fill proxy."
		}
	}
	lines = append(lines, d.paint(note, "2"))
	if len(lines) < d.height-4 {
		lines = append(lines, d.paint("Queued profiles wait for an auto-fill seat.", "2"))
	}
	return d.proxyModal(title, lines, span, []string{"Review", "Back"}, v.button, "Up/Down select   Enter review   Esc back")
}

func (d *dashboard) proxyRouteReview() string {
	v := d.panel.proxies
	r := v.routing
	choice := r.choices[r.cursor]
	title, current := "Change new profile default?", v.defaultMode
	if !r.newProfiles {
		title, current = "Change profile route?", proxyRouteLabel(r.profile.ProxyAssignment)
	}
	var lines []string
	if r.newProfiles {
		lines = append(lines, "Only future profiles will use this default.")
	} else {
		lines = append(lines, "Profile   "+r.profile.Profile)
	}
	lines = append(lines, "Current   "+current)
	next := choice.mode
	if choice.endpoint != nil {
		next += " / " + choice.endpoint.Name
	}
	lines = append(lines, "New       "+next)
	switch choice.mode {
	case "direct":
		lines = append(lines, "Traffic will bypass the proxy.")
	case "manual":
		e := choice.endpoint
		lines = append(lines, e.URL, "Pinned IP  "+e.IP)
		if !e.Available {
			lines = append(lines, "This proxy is unavailable.")
		} else {
			lines = append(lines, "Reserves one fixed seat on this proxy.")
		}
	case "auto-fill":
		lines = append(lines, "Reserve a stable seat. If full, join the queue.")
	case "dynamic":
		lines = append(lines, "Choose an available proxy for each operation.")
	}
	if choice.mode != "direct" {
		if d.policy != nil && d.policy.ProxyFallback == manager.ProxyFallbackDirect {
			lines = append(lines, "Chat and usage checks may connect directly if the proxy is unavailable.")
		} else {
			lines = append(lines, "If no proxy is available, requests will be blocked.")
		}
		lines = append(lines, "Re-login and reset credits require the assigned proxy.",
			"Chat requires the relay. Use Re-login when the token expires.")
	}
	if r.releasesSeat(choice, v) {
		lines = append(lines, "The previous seat will be released.")
	}
	if !r.newProfiles && r.profile.Active {
		lines = append(lines, "Active profile. Existing streams keep their current route.")
	}
	// Keep the profile, route and consequences readable even with long
	// names. Use the standard scrollable confirmation dialog.
	return d.dialog(title, lines, []string{"Apply", "Cancel"}, v.button, "Tab select  Enter confirm  Esc edit")
}
