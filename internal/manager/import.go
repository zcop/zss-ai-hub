package manager

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"zss.local/zai/internal/manager/provider"
)

// ImportHome links shared-home credentials by reference. Native workers
// always stage an isolated copy of the provider's credential set.
func (m *Manager) ImportHome(ctx context.Context, name, home string) (Profile, error) {
	if err := m.available(name); err != nil {
		return Profile{}, err
	}
	if adapter, ok := m.provider.(provider.Worker); ok {
		if home == "" {
			return Profile{}, errors.New("worker import requires an explicit source directory")
		}
		source, err := filepath.Abs(home)
		if err != nil {
			return Profile{}, err
		}
		return m.stage(ctx, name, source, nil, func(staging string) error {
			return adapter.StageWorkerHome(ctx, staging, source)
		})
	}
	if home == "" {
		var err error
		home, err = m.DefaultHome()
		if err != nil {
			return Profile{}, err
		}
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return Profile{}, err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return Profile{}, fmt.Errorf("resolve provider home: %w", err)
	}
	store, err := m.openCredentialStore(home)
	if err != nil {
		return Profile{}, err
	}
	if store != nil {
		working, err := m.DefaultHome()
		if err != nil {
			return Profile{}, err
		}
		if working, err := filepath.EvalSymlinks(working); err != nil || home != working {
			return Profile{}, errors.New("keyring import is only available for the working home")
		}
	}
	r := m.newRecord(name, home)
	if err := m.observe(&r); err != nil {
		return Profile{}, err
	}
	return m.publish(ctx, r, "", r.credential, m.readInstallationID(home))
}

// ImportFile restores an offline credential document into a new private home.
func (m *Manager) ImportFile(ctx context.Context, name, path string) (Profile, error) {
	adapter, ok := m.provider.(provider.FileImporter)
	if !ok {
		return Profile{}, errors.New("this provider does not support file import")
	}
	if err := m.available(name); err != nil {
		return Profile{}, err
	}
	raw, err := readCredentialFile(path)
	if err != nil {
		return Profile{}, fmt.Errorf("read import file: %w", err)
	}
	if _, err := m.provider.ParseCredentials(raw); err != nil {
		return Profile{}, err
	}
	source, err := filepath.Abs(path)
	if err != nil {
		return Profile{}, err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return Profile{}, err
	}
	digest := m.digest(raw)
	if err := m.unregistered(m.db, source, digest); err != nil {
		return Profile{}, err
	}
	return m.stage(ctx, name, source, digest, func(home string) error {
		return adapter.StageCredentials(ctx, home, raw)
	})
}

func (m *Manager) Login(ctx context.Context, name string, deviceAuth bool, terminal Terminal) error {
	_, err := m.LoginProfile(ctx, name, deviceAuth, terminal)
	return err
}

// LoginProfile returns the newly registered identity for dashboard selection.
// A subsequent lookup by name could select a different profile after a rename.
func (m *Manager) LoginProfile(ctx context.Context, name string, deviceAuth bool, terminal Terminal) (Profile, error) {
	adapter, ok := m.provider.(provider.SignIn)
	if !ok {
		return Profile{}, errors.New("this provider does not support interactive sign-in")
	}
	if err := m.available(name); err != nil {
		return Profile{}, err
	}
	return m.stage(ctx, name, "", nil, func(home string) error {
		return adapter.Login(ctx, home, deviceAuth, terminal)
	})
}

func (m *Manager) available(name string) error {
	if !profileName.MatchString(name) {
		return errProfileName
	}
	var exists bool
	err := m.db.QueryRow("SELECT EXISTS(SELECT 1 FROM profiles WHERE provider=? AND name=?)", m.provider.ID(), name).Scan(&exists)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("profile %q already exists", name)
	}
	return nil
}

// Block a known source path and byte-identical backups of a registered
// credential. Two homes refreshing one grant can invalidate each other.
func (m *Manager) unregistered(q rowQuerier, path string, digest []byte) error {
	var exists bool
	err := q.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM profiles p JOIN credential_observations o ON p.id = o.profile_id
		LEFT JOIN working_homes w ON w.profile_id=p.id
		WHERE p.provider=? AND (p.credential_path=? OR o.file_digest=? OR w.credential_path=? OR w.saved_digest=?)
	)`, m.provider.ID(), path, digest, path, digest).Scan(&exists)
	if err != nil {
		return err
	}
	if exists {
		return errors.New("credential file already belongs to a registered profile")
	}
	return nil
}

func (m *Manager) stage(ctx context.Context, name, source string, expected []byte, populate func(string) error) (Profile, error) {
	dir := m.profileDirectory()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Profile{}, err
	}
	target := filepath.Join(dir, name)
	// Renaming a profile leaves its physical home in place. A new login
	// with the old name must get a distinct path, even if the original
	// directory is temporarily missing. Never adopt an unregistered path.
	var reserved bool
	if err := m.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM profiles WHERE provider=? AND home_path=?)",
		m.provider.ID(), target).Scan(&reserved); err != nil {
		return Profile{}, err
	}
	if reserved {
		target = filepath.Join(dir, "profile-"+strings.ToLower(rand.Text()))
	}
	if _, err := os.Lstat(target); err == nil {
		return Profile{}, fmt.Errorf("profile directory %q already exists", name)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Profile{}, err
	}
	staging, err := os.MkdirTemp(dir, ".stage-")
	if err != nil {
		return Profile{}, err
	}
	defer os.RemoveAll(staging)
	if err := populate(staging); err != nil {
		return Profile{}, err
	}
	r := m.newRecord(name, staging)
	if err := m.observe(&r); err != nil {
		return Profile{}, fmt.Errorf("could not validate staged credentials: %w", err)
	}
	if expected != nil && !hmac.Equal(expected, r.digest) {
		return Profile{}, errors.New("credential file changed during validation")
	}
	// An auth-only backup has no associated installation metadata. In
	// particular, a neighboring file need not belong to that backup.
	var installationID string
	if source == "" {
		installationID = m.readInstallationID(staging)
	}
	// Some native clients have multiple on-disk credential formats. The
	// destination does not yet exist, so rebase the observed path.
	if _, ok := m.provider.(provider.Worker); ok {
		rel, err := filepath.Rel(staging, r.credential)
		if err != nil || !filepath.IsLocal(rel) {
			return Profile{}, ErrInvalidCredentials
		}
		r.credential = filepath.Join(target, rel)
	} else {
		r.credential = m.provider.CredentialPath(target)
	}
	r.home = target
	return m.publish(ctx, r, staging, source, installationID)
}

// Never hold a database lock during interactive login or provider validation.
// Unique constraints resolve races with another completed import. A failed
// rename rolls back the catalog. Only move our own directory back on failure.
func (m *Manager) publish(ctx context.Context, r record, staging, source, installationID string) (Profile, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return Profile{}, err
	}
	if source != "" {
		if err := m.unregistered(tx, source, r.digest); err != nil {
			return Profile{}, err
		}
	}
	if err := r.insert(tx); err != nil {
		return Profile{}, err
	}
	if err := saveProfileInstallation(tx, r.ID, installationID); err != nil {
		return Profile{}, err
	}
	if err := ctx.Err(); err != nil {
		return Profile{}, err
	}
	if staging != "" {
		if err := os.Rename(staging, r.home); err != nil {
			return Profile{}, fmt.Errorf("save profile %q: %w", r.Name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		if staging != "" {
			if restoreErr := os.Rename(r.home, staging); restoreErr != nil {
				return Profile{}, fmt.Errorf("catalog commit failed, recover profile %q with --home: %w", r.Name, restoreErr)
			}
		}
		return Profile{}, err
	}
	return r.display(), nil
}
