package manager

import (
	"context"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// ErrUsageUnhealthy is safe for logs. Detailed status stays on each profile.
var ErrUsageUnhealthy = errors.New("one or more enabled profiles failed their last check")

// MonitorRefresh distinguishes a persisted provider failure from a successful
// live check. An unrelated success must not clear an outstanding failure.
// Check the aggregate even on idle ticks so a manual repair can clear it.
func (m *Manager) MonitorRefresh(ctx context.Context) (bool, error) {
	ran, err := m.RefreshDue(ctx)
	if err != nil {
		return ran, err
	}
	if _, supported := m.provider.(provider.WeeklyWindowStarter); supported {
		features, err := m.Features(ctx)
		if err != nil {
			return ran, err
		}
		if features.WeeklyStart {
			if _, err := m.StartWeeklyWindows(ctx); err != nil {
				return ran, err
			}
		}
	}
	if m.pendingWorkerSelection.Swap(false) {
		features, err := m.Features(ctx)
		if err != nil {
			return ran, err
		}
		if features.AutoRefresh {
			if err := m.evaluateAutomatic(ctx, &record{}); err != nil {
				return ran, err
			}
		}
	}
	var unhealthy bool
	err = m.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM live_checks l CROSS JOIN profiles p ON l.profile_id=p.id
		WHERE l.consecutive_failures>0 AND p.provider=? AND p.enabled=1 AND p.removed_at IS NULL
		AND (p.cooldown_until IS NULL OR julianday(p.cooldown_until)<=julianday(?)))`,
		m.provider.ID(), time.Now().UTC()).Scan(&unhealthy)
	if err == nil && unhealthy {
		if _, worker := m.provider.(provider.Worker); !ran && !worker {
			if err := m.recoverRelayQuota(ctx); err != nil {
				return false, err
			}
		}
		err = ErrUsageUnhealthy
	}
	return ran, err
}

// A standby may become eligible between checks, e.g. after a routing
// policy change. Recover the selection for the next request. The monitor
// never replays a turn or issues a usage request for this decision.
func (m *Manager) recoverRelayQuota(ctx context.Context) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var blocked bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM active_profiles a JOIN relay_checks r ON r.profile_id=a.profile_id
		JOIN live_checks l ON l.profile_id=a.profile_id AND l.checked_at=r.checked_at
		WHERE a.provider=? AND r.health=? AND r.http_status=429
		AND COALESCE((SELECT value FROM settings WHERE key='feature.auto-refresh'),'true')='true'
		AND r.checked_at >= (SELECT switched_at FROM switch_history WHERE provider=a.provider ORDER BY id DESC LIMIT 1)
		AND julianday(l.next_check_at)>julianday(?))`, m.provider.ID(), RelayQuotaExhausted, time.Now().UTC()).Scan(&blocked)
	if err != nil || !blocked || !m.relayActive() {
		return err
	}
	// Avoid repeatedly inspecting credentials if the pool is still empty.
	view, err := m.dashboardSnapshot(ctx, tx)
	if err != nil || !view.Preview.Automatic || view.Preview.Reason != "quota" {
		return err
	}
	current, err := m.active(tx)
	if err != nil || !current.relayQuotaBlocked(time.Now()) {
		return err
	}
	_, err = m.applySwitchEvaluation(ctx, tx, current, view.Preview.Policy, true, SwitchOptions{}, WatchTarget{})
	return err
}
