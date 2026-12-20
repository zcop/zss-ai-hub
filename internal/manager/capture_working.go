package manager

import (
	"context"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// CaptureWorkingLogin updates the saved copy of the native login. The
// native owner can differ from the relay selection.
func (m *Manager) CaptureWorkingLogin(ctx context.Context) (profile Profile, result error) {
	adapter, ok := m.provider.(provider.Activation)
	if !ok {
		return profile, errors.New("capturing the working login is unsupported on this platform")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return profile, err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return profile, err
	}
	home, err := m.resolveWorkingHome(tx, false)
	if err != nil {
		return profile, err
	}
	owner, err := m.workingOwner(tx, home)
	if err != nil {
		return profile, err
	}
	if owner.ID == "" || owner.home != home || owner.RemovedAt != nil {
		return profile, errors.New("register the working login before capturing it")
	}
	if owner.busy(time.Now()) {
		return profile, ErrProfileBusy
	}
	lock, err := adapter.LockCredentials(home)
	if err != nil {
		return profile, err
	}
	defer lock.Close()
	raw, err := m.inspect(&owner)
	if err != nil {
		return profile, err
	}
	var changes credentialChanges
	defer func() { result = changes.finish(result) }()
	if err := m.captureOutgoing(tx, adapter, &changes, owner, raw); err != nil {
		return profile, err
	}
	if err := m.unchanged(owner, raw); err != nil {
		return profile, errCredentialConflict
	}
	// Capture just updated the private copy to match the installed grant.
	owner.storage = nil
	if err := m.trackWorkingLogin(tx, owner, home); err != nil {
		return profile, err
	}
	if err := tx.Commit(); err != nil {
		return profile, err
	}
	changes.committed = true
	return owner.display(), nil
}
