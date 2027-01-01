package manager

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
)

var profileName = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9_-]{0,63}|[a-z0-9][a-z0-9._+-]{0,63}@[a-z0-9][a-z0-9.-]{0,62})$`)
var errProfileName = errors.New("profile names must start with a lowercase letter or digit and contain at most 64 lowercase letters, digits, hyphens, or underscores (or a valid email address)")

// An omitted selector uses the command's default. An explicit @ must never
// fall back to the active profile, a due check, or a similarly named login.
func splitProfileRef(ref string) (name, id string, err error) {
	if value, byID := strings.CutPrefix(ref, "@"); byID {
		if value == "" {
			return "", "", ErrProfileUnavailable
		}
		return "", value, nil
	}
	if ref != "" && (!profileName.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".")) {
		return "", "", errProfileName
	}
	return ref, "", nil
}

func (m *Manager) profileDirectory() string {
	return filepath.Join(m.root, "profiles", m.provider.ID())
}

// The pre-catalog draft saved named directories. Adopt each once, including
// missing or invalid logins, without moving any sessions or credentials.
func (m *Manager) registerDirectories(tx *sql.Tx) error {
	result, err := tx.Exec("INSERT OR IGNORE INTO directory_migrations(provider) VALUES (?)", m.provider.ID())
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	// Worker homes must be explicitly staged before being trusted.
	if _, ok := m.provider.(provider.Worker); ok {
		return nil
	}
	dir := m.profileDirectory()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !profileName.MatchString(entry.Name()) {
			continue
		}
		r := m.newRecord(entry.Name(), filepath.Join(dir, entry.Name()))
		m.observe(&r) // Record failures as local status, too.
		if err := r.insert(tx); err != nil {
			return err
		}
		if r.Status == "saved" {
			if err := saveProfileInstallation(tx, r.ID, m.readInstallationID(r.home)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Accounts returns the last observations without opening provider files.
func (m *Manager) Accounts() ([]Profile, error) {
	s, err := m.readProfileSnapshot(context.Background())
	if err != nil {
		return nil, err
	}
	return s.profiles(), nil
}

// SetEnabled changes launch policy without reading credentials or changing
// the last local check. Existing provider processes are unaffected.
func (m *Manager) SetEnabled(ctx context.Context, name string, enabled bool) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	return m.setEnabled(ctx, m.lookup, name, enabled)
}

func (m *Manager) SetEnabledByID(ctx context.Context, id string, enabled bool) (Profile, error) {
	return m.setEnabled(ctx, m.lookupID, id, enabled)
}

func (m *Manager) setEnabled(ctx context.Context, lookup profileLookup, target string, enabled bool) (Profile, error) {
	if w, ok := m.provider.(provider.Worker); ok {
		var p Profile
		err := w.WithWorkerSwitch(m.root, func() error {
			var err error
			p, err = m.updateEnabled(ctx, lookup, target, enabled)
			return err
		})
		return p, err
	}
	return m.updateEnabled(ctx, lookup, target, enabled)
}

func (m *Manager) updateEnabled(ctx context.Context, lookup profileLookup, target string, enabled bool) (Profile, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	r, err := lookup(tx, target)
	if err != nil {
		return Profile{}, err
	}
	if !enabled && r.Active {
		if err := m.selectProfile(tx, "", "disabled"); err != nil {
			return Profile{}, err
		}
		r.Active = false
	}
	if _, err := tx.Exec("UPDATE profiles SET enabled=?,cooldown_until=NULL WHERE id=?", enabled, r.ID); err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	r.Enabled, r.CooldownUntil = enabled, nil
	return m.committedProfile(ctx, r), nil
}

// CheckAccounts refreshes local observations. No provider process or network
// request runs while the catalog transaction is open.
func (m *Manager) CheckAccounts(ctx context.Context) ([]Profile, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	records, err := m.records(tx, false)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.observe(&r)
		if err := r.saveObservation(tx); err != nil {
			return nil, err
		}
	}
	// Credential changes may have invalidated quota rows in this transaction.
	s, err := m.profileSnapshot(ctx, tx, time.Now())
	if err != nil {
		return nil, err
	}
	return s.profiles(), tx.Commit()
}

func (m *Manager) Launch(ctx context.Context, ref string, args []string, terminal Terminal) error {
	launcher, ok := m.provider.(provider.Launcher)
	if !ok {
		return errors.New("this provider does not support launching a client")
	}
	name, id, err := splitProfileRef(ref)
	if err != nil {
		return err
	}
	// As with switch, a selection by stable ID requires a ready profile.
	// The native client always runs in the shared working home.
	r, err := m.selectTarget(ctx, name, id, "launch", activationOptions{requireReady: id != ""})
	if err != nil {
		return err
	}
	return launcher.Launch(ctx, r.home, args, terminal)
}

func (p Profile) cooling(now time.Time) bool {
	return p.CooldownUntil != nil && p.CooldownUntil.After(now)
}
func (p Profile) canLaunch() error {
	if !p.Enabled {
		return fmt.Errorf("profile %q is disabled", p.Name)
	}
	if p.cooling(time.Now()) {
		return fmt.Errorf("profile %q is cooling down until %s", p.Name, p.CooldownUntil.UTC().Format(time.RFC3339))
	}
	return nil
}

// Cooldown leaves the enabled flag and the last health observation intact.
func (m *Manager) Cooldown(ctx context.Context, name string, d time.Duration) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	return m.setHold(ctx, m.lookup, name, d, false)
}

func (m *Manager) CooldownByID(ctx context.Context, id string, d time.Duration) (Profile, error) {
	return m.setHold(ctx, m.lookupID, id, d, false)
}

// ClearHold leaves a concurrent decision to disable the profile intact.
func (m *Manager) ClearHold(ctx context.Context, name string) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	return m.setHold(ctx, m.lookup, name, 0, true)
}

func (m *Manager) ClearHoldByID(ctx context.Context, id string) (Profile, error) {
	return m.setHold(ctx, m.lookupID, id, 0, true)
}

func (m *Manager) setHold(ctx context.Context, lookup profileLookup, target string, d time.Duration, clear bool) (Profile, error) {
	if !clear && d <= 0 {
		return Profile{}, errors.New("cooldown duration must be positive")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	r, err := lookup(tx, target)
	if err != nil {
		return Profile{}, err
	}
	if !r.Enabled {
		return Profile{}, errors.New("cannot change a hold on a disabled profile")
	}
	var until *time.Time
	if !clear {
		t := time.Now().UTC().Add(d)
		until = &t
	}
	if _, err := tx.Exec("UPDATE profiles SET cooldown_until=? WHERE id=?", until, r.ID); err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	r.CooldownUntil = until
	return m.committedProfile(ctx, r), nil
}
