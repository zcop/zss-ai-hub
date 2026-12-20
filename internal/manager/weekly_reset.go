package manager

import (
	"database/sql"
	"time"
)

const weeklyProbeInterval = time.Hour

// Only compare the provider's ordinary weekly window. A short reset,
// a plan change or a spent credit isn't evidence of a wider reset.
func weeklyBalance(family string, q *Quota, now time.Time) *QuotaWindow {
	if q == nil || q.ObservedAt.IsZero() || q.ObservedAt.After(now) {
		return nil
	}
	for i := range q.Windows {
		w := &q.Windows[i]
		if w.Pool == family && w.Window == "weekly" && w.RemainingPercent != nil &&
			(w.ResetAt == nil || w.ResetAt.After(now)) {
			return w
		}
	}
	return nil
}

// A hint only schedules independent readings. Never change another
// profile's cached balance, freshness or eligibility based on this one.
func (r record) observeWeeklyReset(tx *sql.Tx, previous *Quota, now time.Time) error {
	// Follow-up readings can also show an increase. Coalesce them into
	// the same round, including checks made by another manager process.
	if !r.deferWeeklyChecks || now.Sub(r.weeklyHint) < weeklyProbeInterval {
		return nil
	}
	before := weeklyBalance(r.PrimaryFamily(), previous, now)
	after := weeklyBalance(r.PrimaryFamily(), r.Quota, now)
	if before == nil || before.ResetAt == nil || after == nil ||
		!r.Quota.ObservedAt.Equal(now) || r.Quota.Plan != previous.Plan ||
		*after.RemainingPercent <= *before.RemainingPercent ||
		r.Quota.ResetCredits != nil && previous.ResetCredits != nil && *r.Quota.ResetCredits < *previous.ResetCredits {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		r.Provider+".weekly_reset_hint", now.Format(time.RFC3339Nano))
	return err
}

func (r record) lastWeeklyCheck() time.Time {
	last := r.Quota.ObservedAt
	if r.Live.CheckedAt.After(last) {
		last = r.Live.CheckedAt
	}
	if r.weeklyProbe.After(last) {
		last = r.weeklyProbe
	}
	return last
}

// Claim the attempt with the job lease, before network I/O. Even a canceled
// check or a proxy failure that preserves a relay denial consumes this hint.
func (r record) claimWeeklyProbe(tx *sql.Tx, now time.Time) error {
	at := now.Format(time.RFC3339Nano)
	_, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?),(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		r.Provider+".weekly_probe."+r.ID, at, r.Provider+".weekly_probe", at)
	return err
}

// When no regular reading reveals a reset, sample one old zero across
// the provider per hour. The budget is shared across monitor restarts.
func (r record) checkWeeklyBudget(tx *sql.Tx, now time.Time) error {
	var recent bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM settings
		WHERE key=? AND julianday(value)>julianday(?))`,
		r.Provider+".weekly_probe", now.Add(-weeklyProbeInterval)).Scan(&recent)
	if err != nil {
		return err
	}
	if recent {
		return sql.ErrNoRows
	}
	return nil
}
