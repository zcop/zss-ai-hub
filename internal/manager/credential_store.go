package manager

import (
	"bytes"
	"errors"
	"io/fs"

	"zss.local/zai/internal/manager/provider"
)

func (m *Manager) openCredentialStore(home string) (CredentialStore, error) {
	if adapter, ok := m.provider.(provider.StoreOpener); ok {
		return adapter.OpenCredentialStore(home)
	}
	return nil, m.provider.CheckStorage(home)
}

func readStoredCredential(path string, store CredentialStore) ([]byte, error) {
	if store != nil {
		return store.Read()
	}
	return readCredentialFile(path)
}

func (m *Manager) writeCredential(changes *credentialChanges, r record, previous, replacement []byte, guard func() error) error {
	store, err := m.openCredentialStore(r.home)
	if err != nil {
		return err
	}
	if store == nil {
		return changes.write(r.credential, previous, replacement, func() error {
			if err := guard(); err != nil {
				return err
			}
			return m.provider.CheckStorage(r.home)
		})
	}
	if err := guard(); err != nil || bytes.Equal(previous, replacement) {
		return err
	}
	// Verify the observed store even if the operation reports failure. The
	// keyring can complete a write before the helper receives its reply.
	changes.undo = append(changes.undo, func() error {
		current, err := store.Read()
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return err
		}
		switch {
		case bytes.Equal(current, previous):
			return nil
		case bytes.Equal(current, replacement):
			return store.Replace(replacement, previous)
		default:
			return errCredentialConflict
		}
	})
	return store.Replace(previous, replacement)
}
