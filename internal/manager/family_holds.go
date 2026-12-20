package manager

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const schemaV9 = `
CREATE TABLE family_holds (
    profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    family TEXT NOT NULL,
    until_at TEXT NOT NULL,
    PRIMARY KEY (profile_id, family)
);`

func (p Profile) familyHeld(family string, now time.Time) bool {
	return p.FamilyHolds[family].After(now)
}

// SetFamilyHold changes only the requested quota family. A zero duration
// clears its hold, including when another client disabled the profile.
func (m *Manager) SetFamilyHold(ctx context.Context, target, family string, duration time.Duration) (Profile, error) {
	if _, err := m.familyAdapter(family); err != nil {
		return Profile{}, err
	}
	if duration < 0 {
		return Profile{}, errors.New("family hold duration must be positive or zero to clear")
	}
	if m.db == nil {
		return Profile{}, errors.New("a writable catalog is required")
	}
	lookup := m.lookup
	if id, ok := strings.CutPrefix(target, "@"); ok {
		target, lookup = id, m.lookupID
	} else if !profileName.MatchString(target) {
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
	if duration == 0 {
		_, err = tx.ExecContext(ctx, "DELETE FROM family_holds WHERE profile_id=? AND family=?", r.ID, family)
		delete(r.FamilyHolds, family)
	} else {
		until := time.Now().UTC().Add(duration)
		err = writeFamilyHold(ctx, tx, r.ID, family, until)
		if r.FamilyHolds == nil {
			r.FamilyHolds = make(map[string]time.Time)
		}
		r.FamilyHolds[family] = until
	}
	if err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(); err != nil {
		return Profile{}, err
	}
	return r.display(), nil
}

func writeFamilyHold(ctx context.Context, tx *sql.Tx, id, family string, until time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO family_holds(profile_id,family,until_at) VALUES(?,?,?)
		ON CONFLICT(profile_id,family) DO UPDATE SET until_at=excluded.until_at`, id, family, until.UTC().Format(time.RFC3339Nano))
	return err
}
