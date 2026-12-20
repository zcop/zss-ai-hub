package manager

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	ErrProfileBusy        = errors.New("a usage check or model discovery is already running for this profile")
	ErrProfileUnavailable = errors.New("selected profile is no longer available")
)

func (r record) busy(now time.Time) bool {
	return r.busyUntil != nil && r.busyUntil.After(now)
}

func (m *Manager) jobActive(ctx context.Context, job *usageJob) bool {
	return jobActive(ctx, m.db, job)
}

func jobActive(ctx context.Context, q rowQuerier, job *usageJob) bool {
	var active bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM usage_jobs WHERE profile_id=? AND job_id=? AND cancelled=0 AND julianday(expires_at)>julianday(?))", job.record.ID, job.token, time.Now().UTC()).Scan(&active)
	return err == nil && active
}

func (m *Manager) claimUsage(ctx context.Context, name, id string, admit func(*sql.Tx, record) error) (*usageJob, error) {
	return m.claimUsageForProfile(ctx, name, id, false, admit)
}

func (m *Manager) claimUsageForProfile(ctx context.Context, name, id string, active bool, admit func(*sql.Tx, record) error) (*usageJob, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var r record
	switch {
	case active:
		r, err = m.active(tx)
	case name == "" && id == "":
		r, err = m.dueProfile(ctx, tx, now)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err == nil && !r.weeklyDeferral(now).IsZero() {
			err = r.claimWeeklyProbe(tx, now)
		}
	case id == "":
		r, err = m.lookup(tx, name)
	default:
		r, err = m.lookupID(tx, id)
		if err == nil && !r.Enabled {
			return nil, ErrProfileUnavailable
		}
	}
	if err != nil {
		return nil, err
	}
	if !r.Enabled {
		return nil, fmt.Errorf("profile %q is disabled", name)
	}
	if active || name != "" || id != "" {
		if idle, err := m.probeIdle(r); err != nil {
			return nil, err
		} else if !idle {
			return nil, ErrProfileBusy
		}
	}
	if admit != nil {
		if err := admit(tx, r); err != nil {
			return nil, err
		}
	}
	token := rand.Text()
	result, err := tx.Exec(`INSERT INTO usage_jobs(profile_id,job_id,expires_at) VALUES(?,?,?)
		ON CONFLICT(profile_id) DO UPDATE SET job_id=excluded.job_id,expires_at=excluded.expires_at,cancelled=0
		WHERE julianday(usage_jobs.expires_at)<=julianday(?)`, r.ID, token, now.Add(2*time.Minute), now)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, ErrProfileBusy
	}
	// Keep the comparison point across a validated same-account renewal.
	// Inspection still invalidates the cached quota when the file changes.
	previousQuota := r.Quota
	raw, _ := m.inspect(&r) // A file error becomes a scheduled local_error check.
	if err := r.saveObservation(tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &usageJob{record: r, raw: raw, token: token, previousQuota: previousQuota}, nil
}
