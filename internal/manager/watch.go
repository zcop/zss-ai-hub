package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// WatchTarget binds the log cursor to one installed login. An intervening
// switch away and back also changes the activation, even for the same ID.
type WatchTarget struct {
	ID, Home   string
	Activation int64
}

var errWeeklyQuotaDepleted = errors.New("weekly quota is depleted")

func (m *Manager) CheckWatchedUsage(ctx context.Context, target WatchTarget) (SwitchEvaluation, error) {
	if target.ID == "" {
		return SwitchEvaluation{}, ErrProfileUnavailable
	}
	p, _, err := m.refresh(ctx, "", target.ID, usageOptions{watch: target})
	if errors.Is(err, errWeeklyQuotaDepleted) {
		return m.evaluateSwitchForWatch(ctx, false, SwitchOptions{}, target)
	}
	if err != nil {
		return SwitchEvaluation{}, err
	}
	if p.Live == nil || p.Live.Health != "ready" {
		return SwitchEvaluation{Reason: "check_failed", Active: p.Name, ActiveID: p.ID}, nil
	}
	return m.evaluateSwitchForWatch(ctx, false, SwitchOptions{}, target)
}

func (m *Manager) UsageWatchTarget(ctx context.Context) (WatchTarget, error) {
	if err := ctx.Err(); err != nil {
		return WatchTarget{}, err
	}
	return m.watchTarget(m.db)
}

func (m *Manager) watchTarget(q rowQuerier) (WatchTarget, error) {
	if m.relayRunning != nil {
		if running, err := m.relayRunning(m.root); err != nil || running {
			return WatchTarget{}, nil
		}
	}
	var target WatchTarget
	var err error
	now := time.Now().UTC()
	if _, worker := m.provider.(provider.Worker); worker {
		// Native workers run directly from the selected profile home. They do
		// not bind that home through working_homes, which is the shared-home
		// binding used by Codex's standalone mode.
		err = q.QueryRow(`SELECT a.profile_id, p.home_path,
			COALESCE((SELECT max(id) FROM switch_history WHERE provider=a.provider),0)
			FROM active_profiles a JOIN profiles p ON p.id=a.profile_id
			WHERE a.provider=? AND p.enabled=1 AND p.removed_at IS NULL
			AND (p.cooldown_until IS NULL OR julianday(p.cooldown_until)<=julianday(?))`,
			m.provider.ID(), now).Scan(&target.ID, &target.Home, &target.Activation)
	} else {
		home, homeErr := m.configuredHome(q)
		if homeErr != nil {
			return WatchTarget{}, homeErr
		}
		err = q.QueryRow(`SELECT a.profile_id, w.home_path,
			COALESCE((SELECT max(id) FROM switch_history WHERE provider=a.provider),0)
			FROM active_profiles a JOIN working_homes w ON w.profile_id=a.profile_id AND w.provider=a.provider
			JOIN profiles p ON p.id=a.profile_id WHERE a.provider=? AND w.home_path=?
			AND p.enabled=1 AND p.removed_at IS NULL
			AND (p.cooldown_until IS NULL OR julianday(p.cooldown_until)<=julianday(?))`,
			m.provider.ID(), home, now).Scan(&target.ID, &target.Home, &target.Activation)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return WatchTarget{}, nil
	}
	return target, err
}

// ScheduleWatchedUsage can only shorten a successful observation's next
// check deadline. Never override failure backoff, Retry-After or the minimum
// interval between checks. A missing live check is already immediately due.
func (m *Manager) ScheduleWatchedUsage(ctx context.Context, target WatchTarget) error {
	if target.ID == "" {
		return nil
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	active, err := m.watchTarget(tx)
	if err != nil || active != target {
		return err
	}
	r, err := m.lookupID(tx, target.ID)
	now := time.Now()
	if err != nil || r.Live == nil || r.Live.Health != "ready" || r.busy(now) ||
		!r.weeklyDeferral(now).IsZero() {
		return err
	}
	due := r.Live.CheckedAt.Add(time.Minute)
	if r.Live.RetryAt != nil && r.Live.RetryAt.After(due) {
		due = *r.Live.RetryAt
	}
	if !due.Before(r.Live.NextCheckAt) {
		return nil
	}
	if _, err := tx.Exec("UPDATE live_checks SET next_check_at=? WHERE profile_id=?", due.UTC(), target.ID); err != nil {
		return err
	}
	return tx.Commit()
}
