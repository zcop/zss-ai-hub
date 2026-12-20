package manager

import (
	"database/sql"
	"strings"
	"time"
)

// A named pool can reset or become too old for selection before the
// ordinary provider windows expire. Keep earlier provider deadlines.
func (p SwitchPolicy) poolDeadline(next, observed time.Time, windows []QuotaWindow) time.Time {
	if p.QuotaPaused || p.Pools == "" {
		return next
	}
	if limit := observed.Add(time.Duration(p.MaxAgeSeconds) * time.Second); limit.Before(next) {
		next = limit
	}
	for name := range strings.SplitSeq(p.Pools, ",") {
		for _, w := range windows {
			if w.Pool != name || w.ResetAt == nil {
				continue
			}
			reset := *w.ResetAt
			if !reset.After(observed) {
				// Avoid a tight retry loop on an already expired reading.
				reset = observed.Add(time.Minute)
			}
			if reset.Before(next) {
				next = reset
			}
		}
	}
	return next
}

// Apply tighter deadlines to cached readings in the settings transaction.
// Only a policy change needs to revisit these rows. Scheduled checks still
// use the ordinary due query, including after a monitor restart.
func (m *Manager) reschedulePools(tx *sql.Tx, policy SwitchPolicy) error {
	records, err := m.records(tx, false)
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.Live == nil || r.Live.Health != "ready" || r.Quota == nil {
			continue
		}
		next := policy.poolDeadline(r.Live.NextCheckAt, r.Quota.ObservedAt, r.Quota.Windows)
		if retry := r.Live.RetryAt; retry != nil && retry.After(next) {
			next = *retry
		}
		if !next.Before(r.Live.NextCheckAt) {
			continue
		}
		if _, err := tx.Exec("UPDATE live_checks SET next_check_at=? WHERE profile_id=?", next.UTC(), r.ID); err != nil {
			return err
		}
	}
	return nil
}
