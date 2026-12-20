package manager

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"zss.local/zai/internal/manager/provider"
)

// A rename and a SQLite commit cannot be atomic together. After verifying the
// outgoing copy, publish just enough metadata to finish the catalog update
// after a process interruption. No login documents go into this file.
type pendingSwitch struct {
	Home, Detached string
	From, To       string
	Reason         string
	ProviderStore  bool `json:",omitempty"`
	Before, After  []byte
}

var errPendingSwitch = errors.New("unfinished profile switch, reopen ZAI to reconcile the working login")
var errSwitchConflict = errors.New("cannot verify the interrupted switch, check the working and saved logins before retrying")

func (m *Manager) pendingPath() string {
	return filepath.Join(m.root, ".switch-"+m.provider.ID()+".pending")
}

// A monitor or dashboard can outlive the process which made the switch.
// Check again under the SQLite writer lock before using a grant.
func (m *Manager) checkPendingSwitch() error {
	_, err := os.Lstat(m.pendingPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errPendingSwitch
}

func (m *Manager) switchMAC(data []byte) []byte {
	return m.digest(append([]byte("switch\x00"+m.provider.ID()+"\x00"), data...))
}

func (m *Manager) recordSwitch(changes *credentialChanges, home, from string, target record, reason string, before []byte) error {
	store, err := m.openCredentialStore(home)
	if err != nil {
		return err
	}
	p := pendingSwitch{
		Home: home, Detached: changes.created, From: from, To: target.ID,
		Reason: reason, After: target.digest, ProviderStore: store != nil,
	}
	if before != nil {
		p.Before = m.digest(before)
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := m.pendingPath()
	if err := replaceFile(path, append(m.switchMAC(data), data...), m.checkPendingSwitch); err != nil {
		return err
	}
	changes.pending = path
	return nil
}

func clearPendingSwitch(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errPendingSwitch
	}
	return nil
}

// Startup recovery only changes metadata. Never install credentials, start a
// provider or infer a profile from its name or the caller's environment.
func (m *Manager) recoverSwitch() error {
	if err := m.checkPendingSwitch(); !errors.Is(err, errPendingSwitch) {
		return err
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	path := m.pendingPath()
	raw, err := readRegularFile(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return nil // The process holding the writer lock finished normally.
	}
	var p pendingSwitch
	if err != nil || len(raw) <= sha256.Size ||
		!hmac.Equal(raw[:sha256.Size], m.switchMAC(raw[sha256.Size:])) ||
		json.Unmarshal(raw[sha256.Size:], &p) != nil {
		return errSwitchConflict
	}
	store, err := m.openCredentialStore(p.Home)
	if err != nil || (store != nil) != p.ProviderStore {
		return errSwitchConflict
	}
	owner, err := m.workingOwner(tx, p.Home)
	if err != nil {
		return err
	}
	if p.From == p.To && p.Reason == reapplyReason {
		if err := m.recoverReapply(tx, owner, p); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return clearPendingSwitch(path)
	}
	if owner.ID == p.To && owner.storage != nil {
		// Commit succeeded. A later credential rotation is legitimate.
		return clearPendingSwitch(path)
	}
	adapter, ok := m.provider.(provider.Activation)
	working := m.newRecord("", p.Home)
	if !ok || owner.ID != p.From || m.checkHome(working) != nil {
		return errSwitchConflict
	}
	lock, err := adapter.LockCredentials(p.Home)
	if err != nil {
		return switchBlocked(err)
	}
	defer lock.Close()
	live, err := m.currentCredential(working)
	if err != nil {
		return errSwitchConflict
	}
	var digest []byte
	if live != nil {
		digest = m.digest(live)
	}
	switch {
	case hmac.Equal(digest, p.Before):
		// A capture can be newer than the catalog even if the rename
		// never happened. Keep verified rotations without switching.
		err = m.recoverCapture(tx, owner, p, false)
	case hmac.Equal(digest, p.After):
		err = m.completeSwitch(tx, owner, p)
	default:
		return errSwitchConflict
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return clearPendingSwitch(path)
}

func (m *Manager) completeSwitch(tx *sql.Tx, owner record, p pendingSwitch) error {
	target, err := m.lookupID(tx, p.To)
	if err != nil || !target.Enabled || m.observe(&target) != nil || !hmac.Equal(target.digest, p.After) {
		return errSwitchConflict
	}
	if err := m.recoverCapture(tx, owner, p, true); err != nil {
		return err
	}
	if err := target.saveObservation(tx); err != nil {
		return err
	}
	return m.bindWorkingHome(tx, target, p.Home, p.Reason)
}

func (m *Manager) recoverCapture(tx *sql.Tx, owner record, p pendingSwitch, switched bool) error {
	if owner.ID == "" {
		return nil
	}
	saved := owner.storedRecord()
	if p.Detached != "" {
		if saved.home != p.Home || filepath.Dir(p.Detached) != m.profileDirectory() {
			return errSwitchConflict
		}
		saved.home, saved.credential = p.Detached, m.provider.CredentialPath(p.Detached)
	}
	if saved.home == p.Home {
		return errSwitchConflict
	}
	err := m.observe(&saved)
	verified := p.Before != nil && err == nil && hmac.Equal(saved.digest, p.Before)
	if !switched && !verified {
		// Rollback may already have restored or removed the backup.
		return nil
	}
	if switched && p.Before != nil && !verified {
		return errSwitchConflict
	}
	if p.Detached != "" {
		if _, err := tx.Exec("UPDATE profiles SET home_path=?,credential_path=? WHERE id=?", saved.home, saved.credential, owner.ID); err != nil {
			return err
		}
	}
	if err := saved.saveObservation(tx); err != nil {
		return err
	}
	if !switched {
		return m.trackWorkingLogin(tx, saved, p.Home)
	}
	return nil
}
