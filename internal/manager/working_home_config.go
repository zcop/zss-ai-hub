package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"zss.local/zai/internal/manager/provider"
)

func (m *Manager) configuredHome(q rowQuerier) (string, error) {
	if q != nil {
		var selected string
		err := q.QueryRow("SELECT value FROM settings WHERE key=?", m.provider.ID()+".working_home").Scan(&selected)
		if err == nil {
			return selected, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	return m.provider.DefaultHome()
}

func ReadWorkingHome(root string, adapter Provider) (string, error) {
	m, err := PreviewCatalog(root, adapter)
	if err != nil {
		return "", err
	}
	defer m.Close()
	return m.DefaultHome()
}

// SetWorkingHome sets the shared-home preference before first activation.
// An existing binding cannot move while its native login still owns it.
func (m *Manager) SetWorkingHome(ctx context.Context, selected string) (string, error) {
	effective := selected
	var err error
	if effective == "" {
		effective, err = m.provider.DefaultHome()
	} else {
		effective, err = filepath.Abs(effective)
	}
	if err != nil {
		return "", err
	}
	effective = filepath.Clean(effective)
	if !filepath.IsAbs(effective) {
		return "", errors.New("working home must be an absolute path")
	}
	// Resolve an existing parent so a future directory cannot be
	// configured below a link into ZAI's profile storage.
	canonical, err := canonicalHome(effective)
	if err != nil {
		return "", err
	}
	if homeWithin(m.root, canonical) {
		return "", errors.New("choose a working home outside ZAI storage")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return "", err
	}
	if m.relayRunning != nil {
		if running, err := m.relayRunning(m.root); err != nil || running {
			return "", errors.New("stop the relay or linked proxy before changing the working home")
		}
	}
	var bound string
	err = tx.QueryRow("SELECT home_path FROM working_homes WHERE provider=?", m.provider.ID()).Scan(&bound)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if bound != "" && bound != canonical {
		adapter, ok := m.provider.(provider.Activation)
		if !ok {
			return "", errWorkingHomeChanged
		}
		lock, err := adapter.LockCredentials(bound)
		if err != nil {
			return "", err
		}
		defer lock.Close()
		if err := adapter.CheckPaused(bound); err != nil {
			return "", err
		}
		if err := m.releaseEmptyWorkingHome(tx, bound); err != nil {
			return "", err
		}
	}
	key := m.provider.ID() + ".working_home"
	if selected == "" {
		_, err = tx.Exec("DELETE FROM settings WHERE key=?", key)
	} else {
		_, err = tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, canonical)
	}
	if err != nil {
		return "", err
	}
	return canonical, tx.Commit()
}

// Move a binding only after the client has signed out from the old home. The
// stored copy must still match the catalog so no active grant is lost.
func (m *Manager) releaseEmptyWorkingHome(tx *sql.Tx, home string) error {
	owner, err := m.workingOwner(tx, home)
	if err != nil || owner.storage == nil || owner.storage.home == home {
		return errors.New("capture the working login before changing its home")
	}
	raw, err := m.currentCredential(owner)
	if err != nil || raw != nil {
		return errors.New("sign out of the original working home before changing it")
	}
	saved := owner.storedRecord()
	saved.digest = owner.storage.digest
	if err := m.observe(&saved); err != nil || !hmac.Equal(saved.digest, owner.storage.digest) {
		return errors.New("cannot verify the saved copy of the working login")
	}
	if err := saved.saveObservation(tx); err != nil {
		return err
	}
	// The selection remains available for this catalog. Its next native
	// launch will verify and install it in the newly configured home.
	_, err = tx.Exec("DELETE FROM working_homes WHERE provider=?", m.provider.ID())
	return err
}

func canonicalHome(path string) (string, error) {
	parent, suffix := path, ""
	for {
		resolved, err := filepath.EvalSymlinks(parent)
		if err == nil {
			return filepath.Join(resolved, suffix), nil
		}
		if !errors.Is(err, os.ErrNotExist) || parent == filepath.Dir(parent) {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(parent), suffix)
		parent = filepath.Dir(parent)
	}
}

func homeWithin(root, home string) bool {
	relative, err := filepath.Rel(root, home)
	return err == nil && filepath.IsLocal(relative)
}
