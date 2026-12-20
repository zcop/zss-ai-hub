package manager

import (
	"crypto/hmac"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrUnregisteredLogin   = errors.New("the working home contains an unregistered login")
	ErrSwitchBlocked       = errors.New("cannot safely switch the working login")
	ErrSwitchRestartFailed = errors.New("profile switched, but the provider could not restart")
	errWorkingHomeChanged  = errors.New("the working home differs from the one used by this catalog, restore the original home setting")
	errCredentialConflict  = errors.New("credentials changed during activation, retry the switch")
)

// Resolve the native client directory at activation time. A changed shell
// environment must not silently fork an active grant into another home.
func (m *Manager) workingHome(tx *sql.Tx) (string, error) {
	return m.resolveWorkingHome(tx, true)
}

func (m *Manager) resolveWorkingHome(tx *sql.Tx, create bool) (string, error) {
	home, err := m.configuredHome(tx)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("working home must be an absolute path")
	}
	var bound string
	if err := tx.QueryRow("SELECT home_path FROM working_homes WHERE provider=?", m.provider.ID()).Scan(&bound); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if bound == "" && create {
		if err := os.MkdirAll(home, 0o700); err != nil {
			return "", err
		}
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	if bound != "" && home != bound {
		return "", errWorkingHomeChanged
	}
	base := m.profileDirectory()
	if physical, err := filepath.EvalSymlinks(base); err == nil {
		base = physical
	}
	if home == m.root || home == base || strings.HasPrefix(home, base+string(filepath.Separator)) {
		return "", errors.New("choose a working home outside ZAI profile storage")
	}
	return home, nil
}

// A working login can remain on disk after disable or recoverable removal.
// A linked login from an earlier catalog is also its own initial live copy.
func (m *Manager) workingOwner(tx *sql.Tx, home string) (record, error) {
	r, err := scanRecord(m.provider, tx.QueryRow(profileQuery+`
		AND (w.home_path=? OR p.home_path=?) ORDER BY w.profile_id IS NULL LIMIT 1`, m.provider.ID(), home, home))
	if errors.Is(err, sql.ErrNoRows) {
		return record{}, nil
	}
	return r, err
}

func (m *Manager) bindWorkingHome(tx *sql.Tx, r record, home, reason string) error {
	if err := m.trackWorkingLogin(tx, r, home); err != nil {
		return err
	}
	return m.selectProfile(tx, r.ID, reason)
}

func (m *Manager) trackWorkingLogin(tx *sql.Tx, r record, home string) error {
	digest := r.digest
	if r.storage != nil && r.storage.home != home {
		// Re-selecting the active profile does not change its storage file.
		digest = r.storage.digest
	}
	_, err := tx.Exec(`INSERT INTO working_homes(provider,profile_id,home_path,credential_path,saved_digest)
		VALUES(?,?,?,?,?) ON CONFLICT(provider) DO UPDATE SET profile_id=excluded.profile_id,
		home_path=excluded.home_path, credential_path=excluded.credential_path, saved_digest=excluded.saved_digest`,
		r.Provider, r.ID, home, m.provider.CredentialPath(home), digest)
	return err
}

func (m *Manager) validatedSnapshot(r record) ([]byte, error) {
	raw, err := m.currentCredential(r)
	if err != nil {
		return nil, err
	}
	if raw == nil || !hmac.Equal(m.digest(raw), r.digest) {
		return nil, errCredentialConflict
	}
	return raw, nil
}

func switchBlocked(err error) error {
	return fmt.Errorf("%w: %w", ErrSwitchBlocked, err)
}
