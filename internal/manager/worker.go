package manager

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// WorkerTarget is internal launch state. Never serialize a provider home.
type WorkerTarget struct {
	ID                string
	Home              string
	Activation        int64
	CredentialVersion string `json:"-"`
}

func (m *Manager) checkWorker(ctx context.Context, tx *sql.Tx, w provider.Worker, r record) error {
	if filepath.Dir(r.home) != m.profileDirectory() {
		return ErrInvalidCredentials
	}
	if required, err := m.requiredProxy(ctx, tx, r.ID); err != nil {
		return err
	} else if required {
		return errors.New("native worker cannot enforce the required proxy")
	}
	return w.CheckWorker(r.home)
}

// The immediate writer transaction keeps a new turn from reading its
// target until the probe lease is visible. Existing turns hold a shared lock.
// Standby probes use different homes and need no turn barrier.
func (m *Manager) probeIdle(r record) (bool, error) {
	if w, ok := m.provider.(provider.Worker); ok && r.Active {
		return w.WorkerIdle(m.root)
	}
	return true, nil
}

// WorkerTarget is read under the provider's shared turn lock. Release the
// catalog transaction before starting any process or waiting for a reply.
func (m *Manager) WorkerTarget(ctx context.Context) (WorkerTarget, error) {
	w, ok := m.provider.(provider.Worker)
	if !ok {
		return WorkerTarget{}, errors.New("provider has no native worker")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkerTarget{}, err
	}
	defer tx.Rollback()
	r, err := m.active(tx)
	if err != nil {
		return WorkerTarget{}, err
	}
	if err = r.canLaunch(); err != nil {
		return WorkerTarget{}, err
	}
	if r.busy(time.Now()) {
		return WorkerTarget{}, ErrProfileBusy
	}
	check := m.observe(&r)
	if err = r.saveObservation(tx); err != nil {
		return WorkerTarget{}, err
	}
	if check != nil {
		return WorkerTarget{}, errors.Join(check, tx.Commit())
	}
	if err = m.checkWorker(ctx, tx, w, r); err != nil {
		return WorkerTarget{}, err
	}
	target := WorkerTarget{ID: r.ID, Home: r.home, CredentialVersion: string(r.digest)}
	if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(id),0) FROM switch_history WHERE provider=?", m.provider.ID()).Scan(&target.Activation); err != nil {
		return WorkerTarget{}, err
	}
	return target, tx.Commit()
}
