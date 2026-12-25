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
	ID                     string
	Family                 string
	RequiresExplicitFamily bool
	TrackRecovery          bool
	Home                   string `json:"-"`
	Activation             int64
	CredentialVersion      string `json:"-"`
	started                time.Time
}

var (
	ErrWorkerLoginRequired        = errors.New("the selected profile needs re-login")
	ErrWorkerVerificationRequired = errors.New("the selected profile needs account verification")
)

func (r record) workerAccessDenied() bool {
	return r.poolFamilies != nil && r.Live != nil && (r.Live.Health == "auth_required" || r.Live.Health == "verification_required")
}

// WorkerHistoryHome identifies the original history for an explicit resume.
// No launch permission is implied. The selected model may require a
// different profile, whose eligibility is checked under the next turn lock.
func (m *Manager) WorkerHistoryHome(ctx context.Context) (string, error) {
	if _, ok := m.provider.(provider.Worker); !ok {
		return "", errors.New("provider has no native worker")
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	r, err := m.active(tx)
	if err != nil {
		return "", err
	}
	if filepath.Dir(r.home) != m.profileDirectory() {
		return "", ErrInvalidCredentials
	}
	return r.home, nil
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

// Recheck the active login under the worker barrier before acting on a
// cached snapshot, including when the action keeps the same profile.
func (m *Manager) withVerifiedWorker(ctx context.Context, tx *sql.Tx, w provider.Worker, r record, run func() error) error {
	if r.busy(time.Now()) {
		return ErrProfileBusy
	}
	if r.storage != nil || r.Status != "saved" || !r.Enabled || r.cooling(time.Now()) {
		return ErrUsageDiscarded
	}
	return w.WithWorkerSwitch(m.root, func() error {
		if err := m.checkWorker(ctx, tx, w, r); err != nil {
			return err
		}
		if _, err := m.validatedSnapshot(r); err != nil {
			return ErrUsageDiscarded
		}
		return run()
	})
}

// Both sides of a family routing decision must still match the quota
// snapshots in the same catalog transaction, with no worker turn running.
func (m *Manager) validateWorkerRoute(tx *sql.Tx, target record, automatic bool) error {
	current, err := m.active(tx)
	if err != nil {
		return err
	}
	if automatic && current.Status == "missing" {
		// A missing login is itself an invalid-auth trigger. Confirm that
		// the file has not reappeared while taking the exclusive lock.
		if raw, err := m.currentCredential(current); err != nil || raw != nil {
			return ErrCandidateChanged
		}
	} else if _, err := m.validatedSnapshot(current); err != nil {
		return err
	}
	_, err = m.validatedSnapshot(target)
	return err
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
	return m.WorkerTargetForFamily(ctx, "")
}

// A mixed policy has one shared selection, but each workspace must check
// holds and report rejections for its actual model.
func (m *Manager) WorkerTargetForFamily(ctx context.Context, family string) (WorkerTarget, error) {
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
	if family != "" && family != r.PrimaryFamily() {
		if err := r.setWorkerFamily(m.provider, family); err != nil {
			return WorkerTarget{}, err
		}
	}
	check := m.observe(&r)
	if err = r.saveObservation(tx); err != nil {
		return WorkerTarget{}, err
	}
	if check != nil {
		return WorkerTarget{}, errors.Join(check, tx.Commit())
	}
	now := time.Now().UTC()
	if r.workerAccessDenied() && !r.Live.CheckedAt.After(now) && r.Live.NextCheckAt.After(now) {
		if r.Live.Health == "verification_required" {
			return WorkerTarget{}, ErrWorkerVerificationRequired
		}
		return WorkerTarget{}, ErrWorkerLoginRequired
	}
	if r.familyHeld(r.PrimaryFamily(), now) {
		return WorkerTarget{}, ErrWorkerFamilyHeld
	}
	if err = m.checkWorker(ctx, tx, w, r); err != nil {
		return WorkerTarget{}, err
	}
	target := WorkerTarget{ID: r.ID, Family: r.PrimaryFamily(), Home: r.home, CredentialVersion: string(r.digest), started: time.Now().UTC()}
	target.TrackRecovery = r.Live != nil && r.Live.ConsecutiveFailures > 0 && r.relayRecheckPending()
	for _, until := range r.FamilyHolds {
		if until.After(target.started) {
			target.RequiresExplicitFamily = true
			break
		}
	}
	if target.Activation, err = m.relayActivation(tx); err != nil {
		return WorkerTarget{}, err
	}
	return target, tx.Commit()
}
