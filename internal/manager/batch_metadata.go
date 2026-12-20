package manager

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Older catalogs lack settings added since the first import release.
// A preview reads their original values without upgrading the database.
func (m *Manager) loadImportedSettings(ctx context.Context, tx *sql.Tx, item *ImportItem, id string, version int) error {
	interval := "1800"
	if version >= 8 {
		interval = "p.refresh_interval_seconds"
	}
	holds := "'{}'"
	if version >= 9 {
		holds = "(SELECT json_group_object(f.family,f.until_at) FROM family_holds f WHERE f.profile_id=p.id)"
	}
	var data string
	err := tx.QueryRowContext(ctx, "SELECT p.name,p.enabled,p.cooldown_until,"+interval+","+holds+" FROM profiles p WHERE p.id=? AND p.provider=?",
		id, m.provider.ID()).Scan(&item.Name, &item.Enabled, &item.Hold, &item.RefreshIntervalSeconds, &data)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(data), &item.FamilyHolds); err != nil {
		return errors.New("invalid saved family hold")
	}
	now := time.Now()
	for family, until := range item.FamilyHolds {
		if !until.After(now) {
			delete(item.FamilyHolds, family)
		}
	}
	return nil
}

func (m *Manager) importFamilyHolds(source map[string]time.Time, now time.Time) (map[string]time.Time, error) {
	if len(source) == 0 {
		return nil, nil
	}
	holds := make(map[string]time.Time, len(source))
	for family, until := range source {
		if !until.After(now) {
			continue
		}
		if _, err := m.familyAdapter(family); err != nil {
			return nil, err
		}
		holds[family] = until.UTC()
	}
	return holds, nil
}
