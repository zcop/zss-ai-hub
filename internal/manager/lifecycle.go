package manager

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type profileLookup func(rowQuerier, string) (record, error)

// Rename changes only the display name. Home paths and references by profile
// ID remain valid, including for a selected profile.
func (m *Manager) Rename(ctx context.Context, name, newName string) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	return m.rename(ctx, m.lookup, name, newName)
}

// RenameByID keeps a pending edit bound to the selected profile across renames.
func (m *Manager) RenameByID(ctx context.Context, id, newName string) (Profile, error) {
	if id == "" {
		return Profile{}, ErrProfileUnavailable
	}
	return m.rename(ctx, m.lookupID, id, newName)
}

func (m *Manager) rename(ctx context.Context, lookup profileLookup, target, newName string) (Profile, error) {
	if !profileName.MatchString(newName) {
		return Profile{}, errProfileName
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
	if r.Name == newName {
		return r.display(), nil
	}
	// Removed profiles keep their names until restored.
	result, err := tx.Exec(`UPDATE profiles SET name=? WHERE id=? AND NOT EXISTS
		(SELECT 1 FROM profiles WHERE provider=? AND name=?)`, newName, r.ID, r.Provider, newName)
	if err != nil {
		return Profile{}, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return Profile{}, err
	} else if n == 0 {
		return Profile{}, fmt.Errorf("profile %q already exists", newName)
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	r.Name = newName
	return r.display(), nil
}

// Remove hides a standby profile from normal manager operations. Keeping its
// registration intact reserves both paths and avoids copying rotating grants
// or ever moving a linked provider home.
func (m *Manager) Remove(ctx context.Context, name string) (Profile, error) {
	return m.setRemoved(ctx, name, "", true)
}

func (m *Manager) RemoveByID(ctx context.Context, id string) (Profile, error) {
	if id == "" {
		return Profile{}, ErrProfileUnavailable
	}
	return m.setRemoved(ctx, "", id, true)
}

// Restore reinstates the same profile ID, enabled flag and last observations.
func (m *Manager) Restore(ctx context.Context, name string) (Profile, error) {
	return m.setRemoved(ctx, name, "", false)
}

func (m *Manager) RestoreByID(ctx context.Context, id string) (Profile, error) {
	if id == "" {
		return Profile{}, ErrProfileUnavailable
	}
	return m.setRemoved(ctx, "", id, false)
}

func (m *Manager) setRemoved(ctx context.Context, name, id string, remove bool) (Profile, error) {
	if id == "" && !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	var r record
	if id != "" && remove {
		r, err = m.lookupID(tx, id)
		name = r.Name
	} else if id != "" {
		// Restore is the only operation that should resolve a removed ID.
		r, err = scanRecord(m.provider, tx.QueryRow(profileQuery+" AND p.id=?", m.provider.ID(), id))
		if errors.Is(err, sql.ErrNoRows) {
			return Profile{}, ErrProfileUnavailable
		}
		name = r.Name
	} else {
		r, err = scanRecord(m.provider, tx.QueryRow(profileQuery+" AND p.name=?", m.provider.ID(), name))
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, fmt.Errorf("profile %q does not exist", name)
	}
	if err != nil {
		return Profile{}, err
	}
	if remove {
		if r.Active {
			return Profile{}, fmt.Errorf("switch away from active profile %q before removing it", name)
		}
		if r.RemovedAt != nil {
			return Profile{}, fmt.Errorf("profile %q was already removed", name)
		}
		now := time.Now().UTC()
		r.RemovedAt = &now
	} else {
		if r.RemovedAt == nil {
			return Profile{}, fmt.Errorf("profile %q has not been removed", name)
		}
		r.RemovedAt = nil
	}
	if _, err := tx.Exec("UPDATE profiles SET removed_at=? WHERE id=?", r.RemovedAt, r.ID); err != nil {
		return Profile{}, err
	}
	if remove {
		// Keep the egress requirement for future restore. The available
		// seat can be assigned immediately once the profile is removed.
		if _, err := tx.ExecContext(ctx, "UPDATE profile_proxy_assignments SET proxy_id=NULL WHERE profile_id=?", r.ID); err != nil {
			return Profile{}, err
		}
	}
	if err := fillProxySeats(ctx, tx); err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	return r.display(), nil
}

// RemovedAccounts lists recoverable registrations without opening the homes.
func (m *Manager) RemovedAccounts() ([]Profile, error) {
	records, err := m.records(m.db, true)
	if err != nil {
		return nil, err
	}
	profiles := make([]Profile, 0, len(records))
	for _, r := range records {
		profiles = append(profiles, r.display())
	}
	return profiles, nil
}
