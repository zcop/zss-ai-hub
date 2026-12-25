package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// An interrupted native turn does not prove a quota or authentication
// failure. Bring forward the next monitor check without changing health,
// counters, or selection. A newer observation always wins.
func (m *Manager) ScheduleWorkerRecheck(ctx context.Context, target WorkerTarget) error {
	return m.recordWorkerFailure(ctx, target, false)
}

// ReportWorkerQuota is only for a terminal rejection of a known model family.
// Store the signal before probing. A peer workspace can still own a turn,
// in which case the monitor or next turn will perform the check.
func (m *Manager) ReportWorkerQuota(ctx context.Context, target WorkerTarget) error {
	if err := m.recordWorkerFailure(ctx, target, true); err != nil {
		return err
	}
	return m.tryWorkerCheck(ctx, target.ID)
}

func (m *Manager) tryWorkerCheck(ctx context.Context, id string) error {
	err := m.checkWorkerUsage(ctx, id)
	if errors.Is(err, ErrProfileBusy) || errors.Is(err, errNoWorkerCheck) {
		return nil
	}
	return err
}

// Every outcome belongs to the exact activation and credential that ran
// the turn. Account-wide errors are independent of the watched pools.
func (m *Manager) workerObservation(tx *sql.Tx, target WorkerTarget, now time.Time) (record, error) {
	if _, ok := m.provider.(provider.Worker); !ok {
		return record{}, errors.New("provider has no native worker")
	}
	r, err := m.active(tx)
	if err != nil {
		return record{}, err
	}
	activation, err := m.relayActivation(tx)
	if err != nil {
		return record{}, err
	}
	if r.ID != target.ID || activation != target.Activation || !r.Enabled || r.cooling(now) ||
		r.Status != "saved" || target.started.IsZero() || target.started.After(now) ||
		string(r.digest) != target.CredentialVersion || r.Live != nil && r.Live.CheckedAt.After(target.started) ||
		r.Relay != nil && r.Relay.CheckedAt.After(target.started) && !r.uncheckedWorkerSignal(now) {
		return record{}, ErrUsageDiscarded
	}
	// Scheduling only writes catalog state. Taking the exclusive switch
	// lock here would lose the report whenever another turn is active.
	if _, err := m.validatedSnapshot(r); err != nil {
		return record{}, ErrUsageDiscarded
	}
	return r, nil
}

func (m *Manager) recordWorkerFailure(ctx context.Context, target WorkerTarget, quota bool) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	r, err := m.workerObservation(tx, target, now)
	if err != nil {
		return err
	}
	policy, err := m.readPolicy(tx)
	if err != nil {
		return err
	}
	if !r.workerFamilyMatches(policy, target.Family) {
		return ErrUsageDiscarded
	}
	if r.familyHeld(target.Family, now) || r.busy(now) {
		return nil
	}
	next := now.Add(5 * time.Second)
	if quota {
		enabled, err := workerQuotaEnabled(tx, policy)
		if err != nil || !enabled {
			return err
		}
		next = now
		family := target.Family
		// Two workspaces can fail before either one can claim the shared
		// usage check. Keep both signals until the native probe settles them.
		if r.pendingWorkerQuota(policy, now) {
			for _, prior := range r.rejectedWorkerFamilies() {
				if prior != family {
					family = "both"
				}
			}
		}
		if err := saveRelay(tx, &r, UsageResult{Health: workerQuotaPrefix + family}, now); err != nil {
			return err
		}
	} else if r.health(now) != "ready" {
		return nil
	}
	if err := r.advanceWorkerCheck(ctx, tx, next); err != nil {
		return err
	}
	return tx.Commit()
}

func (r record) advanceWorkerCheck(ctx context.Context, tx *sql.Tx, next time.Time) error {
	if r.Live != nil {
		if retry := r.Live.RetryAt; retry != nil && retry.After(next) {
			next = *retry
		}
		if next.Before(r.Live.NextCheckAt) {
			if _, err := tx.ExecContext(ctx, "UPDATE live_checks SET next_check_at=? WHERE profile_id=?", next, r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
