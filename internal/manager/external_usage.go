package manager

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ExternalUsage is operator-supplied metadata kept apart from provider
// observations. It is for reporting and has no effect on account selection.
type ExternalUsage struct {
	Short  *ExternalWindow `json:"short,omitempty"`
	Weekly *ExternalWindow `json:"weekly,omitempty"`
}

type ExternalWindow struct {
	Status           string     `json:"status"`
	RemainingPercent *float64   `json:"remaining_percent,omitempty"`
	ResetAt          *time.Time `json:"reset_at,omitempty"`
	RecordedAt       time.Time  `json:"recorded_at"`
}

type ExternalWindowUpdate struct {
	Status           string
	RemainingPercent *float64
	// A zero time clears the reset. Nil leaves it as stored.
	ResetAt *time.Time
}

func (c ExternalWindowUpdate) empty() bool {
	return c.Status == "" && c.RemainingPercent == nil && c.ResetAt == nil
}

// RecordExternalUsage merges the supplied windows under the catalog writer
// lock. No live observation, policy setting or check deadline is changed.
func (m *Manager) RecordExternalUsage(ctx context.Context, target string, short, weekly ExternalWindowUpdate) (CachedUsageReport, error) {
	var report CachedUsageReport
	if m.db == nil {
		return report, errors.New("a writable catalog is required")
	}
	id, byID := strings.CutPrefix(target, "@")
	if byID && id == "" {
		return report, ErrProfileUnavailable
	}
	if !byID && !profileName.MatchString(target) {
		return report, errProfileName
	}
	if short.empty() && weekly.empty() {
		return report, errors.New("specify a short or weekly usage field to record")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	lookup := m.lookup
	if byID {
		lookup, target = m.lookupID, id
	}
	r, err := lookup(tx, target)
	if err != nil {
		return report, err
	}
	usage, err := readExternalUsage(ctx, tx, r.ID)
	if err != nil {
		return report, err
	}
	if usage == nil {
		usage = &ExternalUsage{}
	}
	now := time.Now().UTC()
	usage.Short, err = mergeExternalWindow(usage.Short, short, now)
	if err != nil {
		return report, err
	}
	usage.Weekly, err = mergeExternalWindow(usage.Weekly, weekly, now)
	if err != nil {
		return report, err
	}
	data, err := json.Marshal(usage)
	if err != nil {
		return report, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO external_usage(profile_id,snapshot) VALUES(?,?)
		ON CONFLICT(profile_id) DO UPDATE SET snapshot=excluded.snapshot`, r.ID, string(data))
	if err != nil {
		return report, err
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	return CachedUsageReport{Account: r.displayAt(now), ExternalUsage: usage}, nil
}

func mergeExternalWindow(previous *ExternalWindow, change ExternalWindowUpdate, now time.Time) (*ExternalWindow, error) {
	if change.empty() {
		return previous, nil
	}
	if change.Status != "" && change.Status != "known" && change.Status != "unknown" {
		return nil, errors.New("external usage status must be known or unknown")
	}
	window := ExternalWindow{Status: "unknown"}
	if previous != nil {
		window = *previous
	}
	if change.RemainingPercent != nil {
		value := *change.RemainingPercent
		if change.Status == "unknown" || !(value >= 0 && value <= 100) {
			return nil, errors.New("external remaining balance requires a known percentage from 0 to 100")
		}
		window.RemainingPercent, window.Status = &value, "known"
	}
	if change.Status != "" {
		window.Status = change.Status
		if change.Status == "unknown" {
			window.RemainingPercent = nil
		}
	}
	if window.Status == "known" && window.RemainingPercent == nil {
		return nil, errors.New("known external usage requires a remaining percentage")
	}
	if change.ResetAt != nil {
		window.ResetAt = nil
		if !change.ResetAt.IsZero() {
			reset := change.ResetAt.UTC()
			window.ResetAt = &reset
		}
	}
	window.RecordedAt = now
	return &window, nil
}

func readExternalUsage(ctx context.Context, q rowQuerier, id string) (*ExternalUsage, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT snapshot FROM external_usage WHERE profile_id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var usage ExternalUsage
	if json.Unmarshal([]byte(raw), &usage) != nil {
		return nil, errors.New("invalid saved external usage observation")
	}
	return &usage, nil
}
