package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"io/fs"
	"time"

	"zss.local/zai/internal/manager/provider"
)

const reapplyReason = "reapply_active"

// ReapplyActive restores a missing working login from its verified saved copy.
// A valid newer working login stays in place.
func (m *Manager) ReapplyActive(ctx context.Context, options SwitchOptions) (Profile, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return Profile{}, err
	}
	r, err := m.active(tx)
	if err != nil {
		return Profile{}, err
	}
	if r.storage == nil {
		return Profile{}, errors.New("the selected profile does not own the working login, select it with zai switch " + m.provider.ID())
	}
	if err := r.canLaunch(); err != nil {
		return Profile{}, err
	}
	if r.busy(time.Now()) {
		return Profile{}, ErrProfileBusy
	}
	if err := m.observe(&r); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return Profile{}, err
		}
		if r.storage.home == r.home || len(r.storage.digest) == 0 {
			return Profile{}, errors.New("no verified saved copy of the working login, re-login to restore it")
		}
		digest := r.storage.digest
		r = r.storedRecord()
		r.digest = digest
		if err := m.observe(&r); err != nil || !hmac.Equal(r.digest, digest) {
			return Profile{}, errors.New("the saved login is missing or changed, re-login to restore it")
		}
		if err := clearReapplyEvidence(tx, &r); err != nil {
			return Profile{}, err
		}
	}
	if err := r.saveObservation(tx); err != nil {
		return Profile{}, err
	}
	err = m.activate(ctx, tx, &r, reapplyReason, activationOptions{reapply: true, restartDaemon: options.RestartDaemon})
	if err != nil && !errors.Is(err, ErrSwitchRestartFailed) {
		return Profile{}, err
	}
	return r.display(), err
}

func clearReapplyEvidence(tx *sql.Tx, target *record) error {
	target.Live, target.Quota, target.Relay = nil, nil, nil
	for _, statement := range []string{
		"DELETE FROM live_checks WHERE profile_id=?",
		"DELETE FROM quota_snapshots WHERE profile_id=?",
		"DELETE FROM relay_checks WHERE profile_id=?",
	} {
		if _, err := tx.Exec(statement, target.ID); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) recoverReapply(tx *sql.Tx, owner record, pending pendingSwitch) error {
	adapter, ok := m.provider.(provider.Activation)
	if !ok || owner.ID != pending.To || owner.storage == nil || owner.home != pending.Home ||
		len(pending.Before) != 0 || !hmac.Equal(owner.storage.digest, pending.After) {
		return errSwitchConflict
	}
	lock, err := adapter.LockCredentials(owner.home)
	if err != nil {
		return switchBlocked(err)
	}
	defer lock.Close()
	if err := m.observe(&owner); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errSwitchConflict
	}
	if err := clearReapplyEvidence(tx, &owner); err != nil {
		return err
	}
	return owner.saveObservation(tx)
}
