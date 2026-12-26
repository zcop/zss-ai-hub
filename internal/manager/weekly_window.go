package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// WeeklyWindowResult only exposes safe, user-facing failure reasons.
type WeeklyWindowResult struct {
	Account Profile `json:"account"`
	Outcome string  `json:"outcome"`         // started, unverified, skipped, failed
	Stage   string  `json:"stage,omitempty"` // initial or defensive
	Reason  string  `json:"reason,omitempty"`
}

type WeeklyWindowReport struct {
	Results []WeeklyWindowResult `json:"results"`
}

const weeklyStartRetryInterval = time.Hour

// Both balances must be measured and full. A missing weekly window, an
// active timer or conflicting measurements do not justify spending quota.
func (p Profile) NeedsWeeklyStart(now time.Time) bool {
	if p.Provider != "codex" || !p.Enabled || p.RemovedAt != nil || p.familyHeld(p.PrimaryFamily(), now) ||
		p.health(now) != "ready" || p.Live.RetryAt != nil && p.Live.RetryAt.After(now) {
		return false
	}
	var short, weekly bool
	for _, w := range p.Quota.Windows {
		if w.Pool != p.PrimaryFamily() {
			continue
		}
		switch w.Window {
		case "short":
			short = true
		case "weekly":
			if w.ResetAt != nil && w.ResetAt.After(now) {
				return false
			}
			weekly = true
		default:
			continue
		}
		if w.RemainingPercent == nil || *w.RemainingPercent != 100 {
			return false
		}
	}
	return short && weekly
}

func (r record) weeklyStartDue(now time.Time) bool {
	if len(r.identity) == 0 || r.cooling(now) || r.familyHeld(r.PrimaryFamily(), now) {
		return false
	}
	defensiveCycle := r.weeklyCountdown.DefensivePing && r.weeklyCountdown.ResetAt != nil && r.weeklyCountdown.ResetAt.After(now)
	initial := !defensiveCycle && (r.weeklyStart.IsZero() || now.Sub(r.weeklyStart) >= weeklyStartRetryInterval) && r.NeedsWeeklyStart(now)
	return initial || r.weeklyCountdownDue(now)
}

func (r record) weeklyCountdownDue(now time.Time) bool {
	state := r.weeklyCountdown
	currentReset := codexWeeklyReset(r.Quota)
	return r.Provider == "codex" && r.Enabled && r.Quota != nil && r.Live != nil &&
		r.health(now) == "ready" && currentReset != nil && currentReset.After(now) &&
		state.ResetAt != nil && state.ResetAt.After(now) &&
		state.Refreshes >= 2 && !state.Anchored && !state.DefensivePing && fullCodexQuota(r.Quota)
}

func fullCodexQuota(q *Quota) bool {
	if q == nil {
		return false
	}
	short, weekly := false, false
	for _, w := range q.Windows {
		if w.Pool != "codex" || w.RemainingPercent == nil || *w.RemainingPercent != 100 {
			continue
		}
		switch w.Window {
		case "short":
			short = true
		case "weekly":
			weekly = true
		}
	}
	return short && weekly
}

func codexWeeklyReset(q *Quota) *time.Time {
	if q == nil {
		return nil
	}
	for i := range q.Windows {
		w := &q.Windows[i]
		if w.Pool == "codex" && w.Window == "weekly" && w.ResetAt != nil && !w.ResetAt.IsZero() {
			return w.ResetAt
		}
	}
	return nil
}

func (r *record) updateWeeklyCountdown(tx *sql.Tx, previous *Quota, now time.Time) error {
	// Keep the cycle marker while a short window is cooling down. A defensive
	// ping may consume a small amount of short-window quota, and deleting the
	// marker here would permit another defensive ping in that same week.
	if r.Provider != "codex" || r.Quota == nil || !fullCodexQuota(r.Quota) {
		return nil
	}
	reset := codexWeeklyReset(r.Quota)
	if reset == nil || reset.IsZero() {
		// Leave a prior marker intact. If its timestamp has expired, the
		// existing missing-timestamp start path can still issue the initial
		// ping. If it is current, this observation is simply incomplete.
		return nil
	}
	state := r.weeklyCountdown
	logObservation := false
	if state.ResetAt == nil || state.ResetAt.Before(now) {
		state = weeklyCountdownState{ResetAt: reset, ObservedAt: now, SpanSeconds: int64(reset.Sub(now) / time.Second), Refreshes: 1}
		logObservation = true
	} else if previous != nil && fullCodexQuota(previous) && now.Sub(state.ObservedAt) >= r.RefreshInterval() {
		previousSpan := time.Duration(state.SpanSeconds) * time.Second
		elapsed := now.Sub(state.ObservedAt)
		currentSpan := reset.Sub(now)
		// A real countdown keeps the absolute reset anchored while the
		// remaining span shrinks by elapsed time. A moving seven-day date is
		// evidence that the provider has not started the weekly window.
		drift := currentSpan - (previousSpan - elapsed)
		if drift < 0 {
			drift = -drift
		}
		state.Anchored = drift <= 2*time.Minute
		state.Refreshes++
		state.ObservedAt = now
		state.ResetAt = reset
		state.SpanSeconds = int64(currentSpan / time.Second)
		logObservation = true
	}
	r.weeklyCountdown = state
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, r.Provider+".weekly_countdown."+r.ID, string(data))
	if err != nil {
		return err
	}
	if !logObservation {
		return nil
	}
	outcome, reason := "observed", "initial full quota"
	if state.Refreshes >= 2 {
		if state.Anchored {
			outcome, reason = "verified", "reset timestamp is counting down"
		} else {
			outcome, reason = "unanchored", "reset timestamp moves with the observation"
		}
	}
	_, err = tx.Exec(`INSERT INTO weekly_window_events(provider,profile_id,stage,outcome,observed_at,reset_at,reason)
		VALUES(?,?,?,?,?,?,?)`, r.Provider, r.ID, "observation", outcome, now, reset, reason)
	return err
}

func (m *Manager) recordWeeklyWindowEvent(profileID, stage, outcome string, resetAt *time.Time, reason string) {
	if stage != "initial" && stage != "defensive" {
		return
	}
	if outcome != "started" && outcome != "unverified" && outcome != "failed" && outcome != "skipped" {
		return
	}
	_, _ = m.db.Exec(`INSERT INTO weekly_window_events(provider,profile_id,stage,outcome,observed_at,reset_at,reason)
		VALUES(?,?,?,?,?,?,?)`, m.provider.ID(), profileID, stage, outcome, time.Now().UTC(), resetAt, reason)
}

// StartWeeklyWindows explicitly starts all eligible idle Codex profiles. It
// never changes the active profile or evaluates automatic switching.
func (m *Manager) StartWeeklyWindows(ctx context.Context) (WeeklyWindowReport, error) {
	return m.startWeeklyWindows(ctx, false)
}

func (m *Manager) monitorWeeklyStart(ctx context.Context) (bool, error) {
	if _, supported := m.provider.(provider.WeeklyWindowStarter); !supported {
		return false, nil
	}
	features, err := m.Features(ctx)
	if err != nil || !features.WeeklyStart {
		return false, err
	}
	report, err := m.startWeeklyWindows(ctx, true)
	var firstFailure error
	var ran bool
	for _, result := range report.Results {
		switch result.Outcome {
		case "started":
			ran = true
		case "failed", "unverified":
			ran = true
			if result.Account.Live != nil && result.Account.Live.ConsecutiveFailures > 0 {
				if firstFailure == nil {
					firstFailure = ErrUsageUnhealthy
				}
				continue
			}
			if firstFailure == nil {
				firstFailure = errors.New("weekly window " + result.Reason)
			}
		}
	}
	if err != nil {
		return ran, err
	}
	return ran, firstFailure
}

func (m *Manager) startWeeklyWindows(ctx context.Context, automatic bool) (WeeklyWindowReport, error) {
	starter, ok := m.provider.(provider.WeeklyWindowStarter)
	if !ok {
		return WeeklyWindowReport{}, errors.New("starting an idle weekly window is unsupported on this platform")
	}
	records, err := m.records(m.db, false)
	if err != nil {
		return WeeklyWindowReport{}, err
	}
	report := WeeklyWindowReport{Results: make([]WeeklyWindowResult, 0)}
	for _, candidate := range records {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if !candidate.weeklyStartDue(time.Now()) {
			continue
		}
		result := m.pingWeeklyWindow(ctx, starter, candidate, automatic)
		if result.Outcome == "unverified" {
			// The ping has released its lease. Verification claims its own
			// lease and may use a newly rotated login for the same account.
			m.verifyWeeklyWindow(ctx, &result)
		}
		resetAt := candidate.weeklyCountdown.ResetAt
		if result.Account.Quota != nil {
			if window := weeklyBalance(candidate.PrimaryFamily(), result.Account.Quota, time.Now()); window != nil {
				resetAt = window.ResetAt
			}
		}
		m.recordWeeklyWindowEvent(candidate.ID, result.Stage, result.Outcome, resetAt, result.Reason)
		report.Results = append(report.Results, result)
		// Automatic weekly starts intentionally visit every eligible profile.
		// Each profile has its own hourly lease, so a reset on one subscription
		// cannot leave the rest of the pool without a weekly reset timestamp.
	}
	return report, ctx.Err()
}

func (m *Manager) pingWeeklyWindow(ctx context.Context, starter provider.WeeklyWindowStarter, candidate record, automatic bool) WeeklyWindowResult {
	stage := "initial"
	if candidate.weeklyCountdownDue(time.Now()) {
		stage = "defensive"
	}
	result := WeeklyWindowResult{Account: candidate.display(), Outcome: "skipped", Stage: stage}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	// The roster may predate another process's ping, a hold, or a route
	// change. Reserve the retry interval and lease in the same transaction.
	job, err := m.claimUsage(ctx, "", candidate.ID, func(tx *sql.Tx, r record) error {
		now := time.Now().UTC()
		if !r.weeklyStartDue(now) || !hmac.Equal(candidate.digest, r.digest) {
			return ErrUsageDiscarded
		}
		if stage == "defensive" {
			r.weeklyCountdown.DefensivePing = true
			data, err := json.Marshal(r.weeklyCountdown)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
				ON CONFLICT(key) DO UPDATE SET value=excluded.value`, r.Provider+".weekly_countdown."+r.ID, string(data)); err != nil {
				return err
			}
		}
		if err := m.allowNativeNetwork(ctx, tx, r.ID); err != nil {
			return err
		}
		if automatic {
			var enabled bool
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM settings WHERE key='feature.weekly-start'),'true')='true'`).Scan(&enabled); err != nil {
				return err
			}
			if !enabled {
				return ErrUsageDiscarded
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
			r.Provider+".weekly_start."+r.ID, now.Format(time.RFC3339Nano))
		return err
	})
	if err != nil {
		switch {
		case errors.Is(err, errProxyNativeOperation):
			result.Reason = "native ping cannot use the assigned proxy"
		case errors.Is(err, ErrProfileBusy):
			result.Reason = "profile busy"
		case errors.Is(err, ErrProfileUnavailable), errors.Is(err, ErrUsageDiscarded):
			result.Reason = "profile or weekly settings changed"
		default:
			result.Outcome, result.Reason = "failed", "could not reserve weekly start"
		}
		return result
	}
	defer m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", job.record.ID, job.token)
	result.Account = job.record.display()
	// The credential inspection inside claimUsage invalidates stale quota.
	if job.raw == nil || !job.record.weeklyStartDue(time.Now()) || !m.jobActive(ctx, job) {
		result.Reason = "profile changed"
		return result
	}
	if err := starter.StartWeeklyWindow(ctx, job.record.home, job.raw); err != nil {
		result.Outcome, result.Reason = "failed", "ping failed"
		return result
	}
	result.Outcome = "unverified"
	return result
}

func (m *Manager) verifyWeeklyWindow(ctx context.Context, result *WeeklyWindowResult) {
	updated, err := m.usageByID(ctx, result.Account.ID, usageOptions{admit: func(tx *sql.Tx, r record) error {
		now := time.Now()
		if r.cooling(now) || r.familyHeld(r.PrimaryFamily(), now) {
			return ErrUsageDiscarded
		}
		return m.allowNativeNetwork(ctx, tx, r.ID)
	}})
	if err == nil {
		result.Account = updated
	}
	now := time.Now()
	if err != nil || !updated.freshQuota(now) || updated.Live.Health != "ready" {
		result.Reason = "ping sent, quota refresh failed"
		return
	}
	if w := weeklyBalance(updated.PrimaryFamily(), updated.Quota, now); w == nil || w.ResetAt == nil {
		result.Reason = "ping sent, weekly reset still unknown"
		return
	}
	result.Outcome = "started"
}
