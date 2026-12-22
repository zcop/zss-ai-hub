package manager

import (
	"context"
	"database/sql"
	"time"
)

// A known weekly zero remains authoritative until its reset.
func (p Profile) weeklyDepletedUntil(now time.Time) time.Time {
	var until time.Time
	if p.Quota == nil || p.Quota.ObservedAt.IsZero() || p.Quota.ObservedAt.After(now) {
		return until
	}
	for _, window := range p.Quota.Windows {
		if window.Pool == p.PrimaryFamily() && window.Window == "weekly" &&
			window.RemainingPercent != nil && *window.RemainingPercent == 0 &&
			window.ResetAt != nil && window.ResetAt.After(now) && window.ResetAt.After(until) {
			until = *window.ResetAt
		}
	}
	return until
}

// Health and scheduling are independent. An empty primary family can
// coexist with a usable alternate family that needs a fresh observation.
func (r record) weeklyDeferral(now time.Time) time.Time {
	if !r.deferWeeklyChecks {
		return time.Time{}
	}
	return r.weeklyDepletedUntil(now)
}

// Other quota families can expire sooner than this scheduled check, and a
// provider's retry deadline can extend past reset.
func (r record) scheduledCheckAt(now time.Time) time.Time {
	if r.Live == nil {
		return time.Time{}
	}
	// Check again after a clock rollback without bypassing Retry-After.
	if r.Live.CheckedAt.After(now) {
		if retry := r.Live.RetryAt; retry != nil && retry.After(now) {
			return *retry
		}
		return now
	}
	next := r.Live.NextCheckAt
	reset := r.weeklyDeferral(now)
	if reset.IsZero() {
		return next
	}
	// A new signal can advance a healthy schedule, including a long
	// custom interval. Failures still wait for their own retry deadline.
	if r.weeklyHint.After(r.lastWeeklyCheck()) && !r.weeklyHint.After(now) && !r.familyHeld(r.PrimaryFamily(), now) {
		if r.Live.Health == "ready" || next.Before(r.weeklyHint) {
			next = r.weeklyHint
		}
	} else if reset.After(next) {
		next = reset
	}
	if retry := r.Live.RetryAt; retry != nil && retry.After(next) {
		return *retry
	}
	return next
}

func (m *Manager) dueProfile(ctx context.Context, tx *sql.Tx, now time.Time) (record, error) {
	// Keep due relay rechecks ahead of the standby backlog even after a
	// switch. Ordinary active checks get priority at most once a minute.
	rows, err := tx.QueryContext(ctx, profileQuery+`
		AND p.enabled=1 AND p.removed_at IS NULL
		AND (p.cooldown_until IS NULL OR julianday(p.cooldown_until)<=julianday(?))
		AND (l.next_check_at IS NULL OR julianday(l.next_check_at)<=julianday(?)
			OR julianday(l.checked_at)>julianday(?)
			OR (l.health='ready' AND julianday(l.checked_at)<=julianday(hint.value)))
		AND (j.expires_at IS NULL OR julianday(j.expires_at)<=julianday(?))
		ORDER BY CASE
			WHEN a.profile_id IS NOT NULL AND
				(l.checked_at IS NULL OR julianday(l.checked_at)<=julianday(?,'-1 minute')) THEN 0
			WHEN l.checked_at=rc.checked_at AND julianday(l.next_check_at)<julianday(l.checked_at,'+1 minute') THEN 1
			ELSE 2 END,
			julianday(l.next_check_at), a.profile_id IS NULL, p.name`, m.provider.ID(), now, now, now, now, now)
	if err != nil {
		return record{}, err
	}
	defer rows.Close()
	var sample record
	for rows.Next() {
		r, err := scanRecord(m.provider, rows)
		if err != nil {
			return record{}, err
		}
		if !r.scheduledCheckAt(now).After(now) {
			if idle, err := m.probeIdle(r); err != nil {
				return record{}, err
			} else if !idle {
				continue
			}
			return r, nil
		}
		// Prefer regular work and signaled checks over an exploratory
		// check. Rotate by oldest attempt, even if the active is empty.
		if r.Live.NextCheckAt.After(now) || r.weeklyDeferral(now).IsZero() ||
			r.familyHeld(r.PrimaryFamily(), now) || r.Live.RetryAt != nil && r.Live.RetryAt.After(now) {
			continue
		}
		if last := r.lastWeeklyCheck(); now.Sub(last) >= weeklyProbeInterval &&
			(sample.ID == "" || last.Before(sample.lastWeeklyCheck())) {
			sample = r
		}
	}
	if err := rows.Err(); err != nil {
		return record{}, err
	}
	if sample.ID != "" {
		return sample, sample.checkWeeklyBudget(tx, now)
	}
	return record{}, sql.ErrNoRows
}
