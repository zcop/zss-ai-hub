package manager

import (
	"bytes"
	"crypto/hmac"
	"database/sql"
	"errors"
	"os"

	"zss.local/zai/internal/manager/provider"
)

func (m *Manager) captureOutgoing(tx *sql.Tx, adapter provider.Activation, changes *credentialChanges, owner record, live []byte) error {
	if owner.storage == nil || owner.storage.home == owner.home {
		// An imported working home is still registered by reference. Detach
		// its login on first switch away. Nothing else in that home moves.
		if err := os.MkdirAll(m.profileDirectory(), 0o700); err != nil {
			return err
		}
		dir, err := os.MkdirTemp(m.profileDirectory(), "profile-")
		if err != nil {
			return err
		}
		changes.created = dir
		if err := adapter.PrepareProfileHome(dir); err != nil {
			return err
		}
		store := &profileStorage{home: dir, credential: m.provider.CredentialPath(dir)}
		if _, err := tx.Exec("UPDATE profiles SET home_path=?,credential_path=? WHERE id=?", store.home, store.credential, owner.ID); err != nil {
			return err
		}
		owner.storage = store
	}
	if live == nil {
		// The client may have logged out. Keep any previously saved login intact,
		// or leave an empty private home for later same-profile re-login.
		saved := owner.storedRecord()
		m.observe(&saved)
		return saved.saveObservation(tx)
	}
	if err := m.savePrivateCopy(adapter, changes, owner, live); err != nil {
		return err
	}
	return owner.saveObservation(tx)
}

func (r record) storedRecord() record {
	if r.storage != nil {
		r.home, r.credential = r.storage.home, r.storage.credential
		r.storage = nil
	}
	return r
}

// The saved copy can lag behind the live file while the client rotates its grant.
// Do not overwrite an independent edit or a second client's rotation.
func (m *Manager) savePrivateCopy(adapter provider.CredentialLocker, changes *credentialChanges, owner record, raw []byte) error {
	store := owner.storage
	if store == nil || store.home == owner.home {
		return nil
	}
	saved := owner.storedRecord()
	if err := m.checkHome(saved); err != nil {
		return err
	}
	if err := changes.lock(adapter, store.home); err != nil {
		return err
	}
	before, err := m.currentCredential(saved)
	if err != nil {
		return err
	}
	if before != nil && !bytes.Equal(before, raw) && !hmac.Equal(store.digest, m.digest(before)) {
		return errors.New("the stored profile was modified independently, leaving both logins unchanged")
	}
	return changes.write(store.credential, before, raw, func() error {
		if err := adapter.CheckCapture(store.home, raw); err != nil {
			return err
		}
		if err := changes.checkPaused(adapter); err != nil {
			return err
		}
		if m.unchanged(saved, before) != nil {
			return errCredentialConflict
		}
		return nil
	})
}
