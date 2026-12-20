package manager

import (
	"context"
	"database/sql"
	"errors"

	"zss.local/zai/internal/manager/provider"
)

// The installation ID is optional provider metadata. Missing or unreadable
// files must not block a credential import or create a replacement ID.
func (m *Manager) readInstallationID(home string) string {
	adapter, ok := m.provider.(provider.Installation)
	if !ok {
		return ""
	}
	raw, err := readRegularFile(adapter.InstallationIDPath(home), 128)
	if err != nil {
		return ""
	}
	return adapter.ParseInstallationID(raw)
}

func saveProfileInstallation(tx *sql.Tx, profileID, installationID string) error {
	if installationID == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO profile_installations(profile_id, installation_id) VALUES (?, ?)
		ON CONFLICT(profile_id) DO NOTHING`, profileID, installationID)
	return err
}

type InstallationImport struct {
	Imported     int `json:"imported"`
	AlreadySaved int `json:"already_saved"`
	Skipped      int `json:"skipped"`
}

// ImportInstallationIDs fills missing metadata from registered profile homes.
// For the working login, use its registered storage home instead of the
// shared home that the relay client uses across profiles.
func (m *Manager) ImportInstallationIDs(ctx context.Context) (InstallationImport, error) {
	var result InstallationImport
	if _, ok := m.provider.(provider.Installation); !ok {
		return result, errors.New("installation ID import is unsupported for this provider")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if err := m.checkPendingSwitch(); err != nil {
		return result, err
	}
	profiles, err := m.records(tx, false)
	if err != nil {
		return result, err
	}
	for _, profile := range profiles {
		if err := ctx.Err(); err != nil {
			return InstallationImport{}, err
		}
		var exists bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM profile_installations WHERE profile_id=?)", profile.ID).Scan(&exists)
		if err != nil {
			return InstallationImport{}, err
		}
		if exists {
			result.AlreadySaved++
			continue
		}

		stored := profile.storedRecord()
		if len(stored.digest) == 0 || m.checkHome(stored) != nil {
			result.Skipped++
			continue
		}
		before, err := m.inspect(&stored)
		if err != nil {
			result.Skipped++
			continue
		}
		id := m.readInstallationID(stored.home)
		if id == "" || m.unchanged(stored, before) != nil {
			result.Skipped++
			continue
		}
		if err := saveProfileInstallation(tx, profile.ID, id); err != nil {
			return InstallationImport{}, err
		}
		result.Imported++
	}
	if err := tx.Commit(); err != nil {
		return InstallationImport{}, err
	}
	return result, nil
}

// Only operations that need this identifier load it. Public profile reads
// keep their existing schema and work before the catalog is migrated.
func (m *Manager) profileInstallationID(q rowQuerier, profileID string) (string, error) {
	var id string
	err := q.QueryRow("SELECT installation_id FROM profile_installations WHERE profile_id=?", profileID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	adapter, ok := m.provider.(provider.Installation)
	if !ok {
		return "", nil
	}
	return adapter.ParseInstallationID([]byte(id)), nil
}
