package manager

import (
	"context"
	"crypto/hmac"
	"errors"
	"os"
	"path/filepath"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// Never hold the turn lock while the user visits the provider's sign-in page.
// The old and new login must agree on both identity and credential layout.
func (m *Manager) renewWorker(ctx context.Context, w provider.Worker, r record, alternate bool, t Terminal) error {
	signIn, ok := w.(provider.SignIn)
	if !ok {
		return errors.New("native worker cannot sign in")
	}
	if r.busy(time.Now()) {
		return ErrProfileBusy
	}
	before, err := m.currentCredential(r)
	if err != nil {
		return err
	}
	original, err := m.provider.ParseCredentials(before)
	if err != nil || !m.matches(r, original) {
		return errIdentityMismatch
	}
	staging, err := os.MkdirTemp(m.root, ".relogin-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err = signIn.Login(ctx, staging, alternate, t); err != nil {
		return err
	}
	fresh := m.newRecord(r.Name, staging)
	if filepath.Base(fresh.credential) != filepath.Base(r.credential) {
		return errors.New("credential format changed, import the new login separately")
	}
	raw, err := m.currentCredential(fresh)
	if err != nil {
		return err
	}
	info, err := m.provider.ParseCredentials(raw)
	if err != nil || !m.matches(r, info) {
		return errIdentityMismatch
	}
	return w.WithWorkerSwitch(m.root, func() (result error) {
		tx, err := m.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		current, err := m.lookupID(tx, r.ID)
		if err != nil {
			return err
		}
		if current.home != r.home || current.credential != r.credential || !m.matches(current, info) || !hmac.Equal(current.digest, r.digest) {
			return errConcurrentChange
		}
		if current.busy(time.Now()) {
			return ErrProfileBusy
		}
		if err = m.checkWorker(ctx, tx, w, current); err != nil {
			return err
		}
		if err = m.unchanged(current, before); err != nil {
			return err
		}
		var changes credentialChanges
		defer func() { result = changes.finish(result) }()
		if err = m.writeCredential(&changes, current, before, raw, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return m.unchanged(current, before)
		}); err != nil {
			return err
		}
		if err = m.observe(&current); err != nil {
			return err
		}
		if err = current.saveObservation(tx); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		changes.committed = true
		return nil
	})
}
