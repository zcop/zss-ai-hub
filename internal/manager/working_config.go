package manager

import (
	"context"
	"time"
)

// EditWorkingConfig coordinates an explicit provider config operation with
// shared-login changes and daemon admission. The adapter owns the edit.
func (m *Manager) EditWorkingConfig(ctx context.Context, edit func(home string) error) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return err
	}
	home, err := m.resolveWorkingHome(tx, false)
	if err != nil {
		return err
	}
	owner, err := m.workingOwner(tx, home)
	if err != nil {
		return err
	}
	if owner.busy(time.Now()) {
		return ErrProfileBusy
	}
	return edit(home)
}
