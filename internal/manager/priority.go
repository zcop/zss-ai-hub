package manager

import "context"

// SetPriority changes the order of future standby choices. It never activates
// a profile, changes its eligibility or writes the provider's switch policy.
func (m *Manager) SetPriority(ctx context.Context, name string, priority bool) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	return m.setPriority(ctx, m.lookup, name, priority)
}

func (m *Manager) SetPriorityByID(ctx context.Context, id string, priority bool) (Profile, error) {
	if id == "" {
		return Profile{}, ErrProfileUnavailable
	}
	return m.setPriority(ctx, m.lookupID, id, priority)
}

func (m *Manager) setPriority(ctx context.Context, lookup profileLookup, target string, priority bool) (Profile, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	r, err := lookup(tx, target)
	if err != nil {
		return Profile{}, err
	}
	// Keep the preference across renames and login renewals. Unmarked
	// profiles need no setting, including in existing catalogs.
	key := r.Provider + ".priority." + r.ID
	if priority {
		_, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?, 'true')
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key)
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM settings WHERE key=?", key)
	}
	if err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	r.Priority = priority
	return r.display(), nil
}
