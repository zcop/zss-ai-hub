package tui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"zss.local/zai/internal/manager"
)

type refillPreview struct {
	credits     []manager.RefillCredit
	until       time.Time
	review, use bool
	layout      refillLayout
}

// Only the worker writes result. Publication through complete synchronizes
// the read, and closing the panel discards a late list of credit IDs.
type refillRequest struct {
	result   manager.RefillResult
	name     string
	spending bool
}

func (d *dashboard) startRefill(p manager.Profile, creditID string) operation {
	request := &refillRequest{name: p.Name, spending: creditID != ""}
	d.busy, d.refillRequest = true, request
	d.message = "Checking reset credits"
	if request.spending {
		d.message = "Refilling usage"
	}
	// Drop the preview before starting a redemption, including on failure.
	d.panel = panel{kind: panelRefill, id: p.ID, name: p.Name}
	d.dialogLayout = dialogLayout{}
	return func(ctx context.Context, m *manager.Manager) string {
		result, err := m.RefillByID(ctx, p.ID, creditID, request.spending)
		switch {
		case errors.Is(err, manager.ErrRefillUnknown):
			return unknownRefill
		case errors.Is(err, manager.ErrRefillRoute):
			return "Could not use the assigned proxy. Check Proxy Manager (P)."
		case errors.Is(err, manager.ErrRefillRead):
			return "Could not read reset credits. Check the login and connection."
		case errors.Is(err, manager.ErrRefillUnsupported):
			return "Reset credits are unavailable for this route on this platform."
		case errors.Is(err, manager.ErrProfileBusy):
			return "Another check is running. Try again shortly."
		case errors.Is(err, manager.ErrRefillUnavailable):
			return "Credit expired or unavailable. Check again."
		case errors.Is(err, manager.ErrProfileUnavailable), errors.Is(err, manager.ErrUsageDiscarded):
			return "Profile changed. Check reset credits again."
		case request.spending:
			if err != nil || result.ProfileID != p.ID || result.CreditID != creditID {
				return unknownRefill
			}
			return refillOutcome(result)
		case err != nil:
			return "Could not check credits. Use Shift+K to check profile health."
		case result.ProfileID != p.ID || result.Name != p.Name:
			return "Profile changed. Check reset credits again."
		case result.AvailableCount == nil:
			return "Codex did not report reset credit availability."
		case *result.AvailableCount == 0:
			return "No reset credits available."
		case len(result.Credits) == 0:
			return fmt.Sprintf("Codex reports %d available but supplied no usable credit IDs.", *result.AvailableCount)
		}
		request.result = result
		return ""
	}
}

const unknownRefill = "Outcome unknown. Check credits before retrying."

func refillOutcome(result manager.RefillResult) string {
	switch result.Outcome {
	case "noCredit":
		return "No reset credits available."
	case "nothingToReset":
		return "No usage window needs a reset."
	case "reset", "alreadyRedeemed":
		notice := "Usage refilled."
		if result.Outcome == "alreadyRedeemed" {
			notice = "Credit already used."
		}
		if !result.QuotaRefreshed {
			return notice + " Quota refresh failed. Use K."
		}
		return notice + " Quota refreshed."
	}
	return unknownRefill
}

func (d *dashboard) finishRefill(message string) {
	request := d.refillRequest
	d.refillRequest, d.message = nil, ""
	if d.panel.kind != panelRefill {
		if request.spending {
			// The cursor may have moved while this operation was hidden.
			d.message = middle(request.name, 16) + "  " + message
		}
		return
	}
	d.panel.text = message
	if len(request.result.Credits) != 0 {
		d.panel.refill = &refillPreview{credits: request.result.Credits, until: time.Now().Add(5 * time.Minute)}
	}
}

func (r *refillPreview) expired(index int, now time.Time) bool {
	expires := r.credits[index].ExpiresAt
	return !r.until.After(now) || expires != nil && !expires.After(now)
}

func (d *dashboard) refillKey(key byte) operation {
	v := &d.panel
	r := v.refill
	switch {
	case key == 27 || key == 'q' || key == 'Q' || key == 'n' || key == 'N':
		if r != nil {
			d.message = "Refill canceled."
		}
		d.panel = panel{}
	case r == nil:
		if key == '\r' || key == '\n' || key == ' ' {
			d.panel = panel{}
		} else {
			d.scrollDialog(key)
		}
	case d.busy:
		return nil
	case r.review:
		// Do not accept buffered input from the keypress that opened the
		// dialog. The user must see the target and the default Cancel first.
		if !r.layout.confirm || r.expired(v.offset, time.Now()) {
			return nil
		}
		switch key {
		case keyLeft, keyRight, '\t', keyBackTab:
			r.use = !r.use
		case '\r', '\n':
			if !r.use {
				return d.refillKey(27)
			}
			p, ok := d.selected()
			if !ok || p.ID != v.id || p.Name != v.name || !p.Enabled || p.Status != "saved" || p.AuthMode != "chatgpt" {
				d.panel = panel{kind: panelNotice, text: "Profile changed. Check reset credits again."}
				return nil
			}
			return d.startRefill(p, r.credits[v.offset].ID)
		}
	case key == keyUp || key == 'k':
		v.offset = max(0, v.offset-1)
	case key == keyDown || key == 'j':
		v.offset = min(len(r.credits)-1, v.offset+1)
	case key == keyHome:
		v.offset = 0
	case key == keyEnd:
		v.offset = len(r.credits) - 1
	case key == keyPageUp:
		v.offset = max(0, v.offset-d.creditRows())
	case key == keyPageDown:
		v.offset = min(len(r.credits)-1, v.offset+d.creditRows())
	case key == '\r' || key == '\n':
		r.review = !r.expired(v.offset, time.Now())
	}
	return nil
}
