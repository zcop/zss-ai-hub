package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const workerAuthCheck = "worker_auth_check"

var errNoWorkerCheck = errors.New("no pending worker check")

// A CLI error can carry a provider status, but need not have one.
func validWorkerOutcome(health string, status int) bool {
	switch health {
	case "ok", "network_error", "timeout":
		return status == 0
	case "auth_check":
		return status == 0 || status == 401
	case "verification_required", "forbidden":
		return status == 0 || status == 403
	case "unavailable", "rate_limited":
		return status == 0 || relayHealth(status) == health
	}
	return false
}

// ReportWorkerOutcome receives only normalized evidence. A native worker
// may have run tools before failing, so this selects for future turns only.
func (m *Manager) ReportWorkerOutcome(ctx context.Context, target WorkerTarget, health string, status int) error {
	if !validWorkerOutcome(health, status) {
		return ErrUsageDiscarded
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	r, err := m.workerObservation(tx, target, now)
	if err != nil || r.busy(now) {
		return err
	}
	// A queued quota probe will check the same login. Neither a network
	// failure nor an overlapping success should erase that evidence.
	policy, err := m.readPolicy(tx)
	if err != nil {
		return err
	}
	pending, err := r.workerCheckDue(tx, policy, now)
	if err != nil {
		return err
	}
	if health == "auth_check" {
		enabled, err := workerAutoRefresh(tx)
		if err != nil || !enabled {
			return err
		}
		if !pending {
			if err := saveRelay(tx, &r, UsageResult{Health: workerAuthCheck, HTTPStatus: status}, now); err != nil {
				return err
			}
		}
		if err := r.advanceWorkerCheck(ctx, tx, now); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return m.tryWorkerCheck(ctx, target.ID)
	}
	if pending && health != "verification_required" {
		return nil
	}
	if (health == "network_error" || health == "timeout") && r.keepHealthOnDisconnect(now) {
		return nil
	}
	if err := saveRelayResult(tx, &r, UsageResult{Health: health, HTTPStatus: status}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	switch health {
	case "verification_required", "forbidden", "unavailable", "rate_limited":
		return m.evaluateAutomatic(ctx, &r)
	}
	return nil
}

func workerAutoRefresh(tx *sql.Tx) (bool, error) {
	var enabled bool
	err := tx.QueryRow("SELECT COALESCE((SELECT value FROM settings WHERE key='feature.auto-refresh'),'true')='true'").Scan(&enabled)
	return enabled, err
}

func (r record) uncheckedWorkerSignal(now time.Time) bool {
	return r.Active && r.Relay != nil && (r.Relay.Health == workerAuthCheck || len(r.rejectedWorkerFamilies()) != 0) &&
		!r.Relay.CheckedAt.After(now) && now.Sub(r.Relay.CheckedAt) < failureBindingLifetime &&
		(r.Live == nil || r.Live.CheckedAt.Before(r.Relay.CheckedAt))
}

func (r record) workerCheckDue(tx *sql.Tx, p SwitchPolicy, now time.Time) (bool, error) {
	if !r.uncheckedWorkerSignal(now) || r.cooling(now) ||
		r.Live != nil && (r.Live.NextCheckAt.After(now) || r.Live.RetryAt != nil && r.Live.RetryAt.After(now)) {
		return false, nil
	}
	if r.Relay.Health == workerAuthCheck {
		return workerAutoRefresh(tx)
	}
	if !r.pendingWorkerQuota(p, now) {
		return false, nil
	}
	return workerQuotaEnabled(tx, p)
}

// Admission repeats all guards under the normal usage lease. A native
// usage check can renew credentials without submitting another prompt.
func (m *Manager) checkWorkerUsage(ctx context.Context, id string) error {
	// Give the adapter time to return its own timeout observation and
	// release the lease. A caller cancellation still discards the check.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := m.usageByID(ctx, id, usageOptions{evaluate: true, admit: func(tx *sql.Tx, r record) error {
		policy, err := m.readPolicy(tx)
		if err != nil {
			return err
		}
		due, err := r.workerCheckDue(tx, policy, time.Now())
		if err != nil {
			return err
		}
		if !due {
			return errNoWorkerCheck
		}
		if _, err := m.validatedSnapshot(r); err != nil {
			return ErrUsageDiscarded
		}
		return nil
	}})
	return err
}
