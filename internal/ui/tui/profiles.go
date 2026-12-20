package tui

import (
	"slices"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/ui"
)

const (
	roleStandby  = ui.RoleStandby
	roleOut      = ui.RoleOut
	roleDisabled = ui.RoleDisabled
)

// Display and sort by the same rotation decision, independent of row order.
func (d *dashboard) role(p manager.Profile) ui.RotationRole {
	return ui.DashboardRole(p, d.eligibleIDs[p.ID])
}

func (d *dashboard) selectedSwitch() (manager.SwitchPreview, *manager.SwitchPolicy, string) {
	if p, ok := d.selected(); ok && p.Provider == agyID {
		return d.agyPreview, &d.agyPreview.Policy, d.agyNext
	}
	return d.preview, d.policy, d.candidateID
}

func (d *dashboard) selected() (manager.Profile, bool) {
	if d.cursor < 0 || d.cursor >= len(d.rows) {
		return manager.Profile{}, false
	}
	return d.rows[d.cursor], true
}

// The cursor belongs to a profile ID. Filtering can hide it temporarily.
// Deletion cancels any targeted dialog and requires a deliberate new selection.
func (d *dashboard) update(rows []manager.Profile) {
	prev, ok := d.selected()
	id := d.hiddenID
	if ok {
		id = prev.ID
	}
	if d.focusID != "" {
		id, d.focusID, d.query = d.focusID, "", ""
	}
	d.all = rows
	d.rows = make([]manager.Profile, 0, len(rows))
	found := false
	for _, p := range rows {
		if id != "" && p.ID == id {
			found = true
			if d.login != nil && d.login.id == id {
				d.login.name = p.Name
			}
		}
		if strings.Contains(p.Name, d.query) {
			d.rows = append(d.rows, p)
		}
	}
	if id != "" && !found {
		d.selectionLost = true
		d.message = "Profile removed. Select another with Up/Down."
		id = ""
	}
	now := time.Now()
	slices.SortFunc(d.rows, func(a, b manager.Profile) int { return d.compare(a, b, now) })
	d.cursor, d.hiddenID = -1, id
	for i, p := range d.rows {
		if id != "" && p.ID == id {
			d.cursor, d.hiddenID, d.selectionLost = i, "", false
			break
		}
		if id == "" && !d.selectionLost && (i == 0 || p.Active) {
			d.cursor = i
		}
	}
	d.checkTarget()
}

func (d *dashboard) navigate(key byte) {
	switch key {
	case 's', 'S', '-':
		if key == '-' {
			d.reverse = !d.reverse
		} else {
			d.order = (d.order + 1) % len(d.visibleOrders())
			d.reverse = false
		}
		d.update(d.catalog())
		if !d.busy {
			d.message = "Sorted by " + d.sortLabel() + ". S next column   - reverse"
		}
		return
	case keyHome:
		d.cursor = 0
	case keyEnd:
		d.cursor = len(d.rows) - 1
	case keyUp, 'k':
		d.cursor--
		if d.cursor < 0 {
			d.cursor = len(d.rows) - 1
		}
	case keyDown, 'j':
		d.cursor++
		if d.cursor == len(d.rows) {
			d.cursor = 0
		}
	case keyPageUp:
		d.cursor -= d.capacity()
	case keyPageDown:
		d.cursor += d.capacity()
	}
	d.cursor = min(len(d.rows)-1, max(0, d.cursor))
	if d.cursor >= 0 {
		d.selectionLost, d.hiddenID = false, ""
		if !d.busy {
			d.message = ""
		}
	}
}

func (d *dashboard) catalog() []manager.Profile {
	if d.all == nil {
		return d.rows
	}
	return d.all
}

func (d *dashboard) applyFilter(query string) {
	d.filterDraft = nil
	d.query = strings.ToLower(query)
	d.update(d.catalog())
}

func (d *dashboard) filterKey(key byte) {
	s := *d.filterDraft
	switch key {
	case 27:
		d.filterDraft = nil
	case 7:
		d.applyFilter("")
	case '\n', '\r':
		d.applyFilter(s)
	case 8, 127:
		if len(s) > 0 {
			*d.filterDraft = s[:len(s)-1]
		}
	default:
		if key >= ' ' && key < 127 && len(s) < 64 {
			*d.filterDraft += string(key)
		}
	}
}

func (d *dashboard) selectedNextID() string {
	if p, ok := d.selected(); ok && p.Provider == agyID {
		return d.agyNext
	}
	return d.candidateID
}
