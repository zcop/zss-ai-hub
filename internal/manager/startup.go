package manager

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
)

// Auto-start belongs to the manager installation. Changing it never changes
// a running service or the profile switching policy.
const autoStartKey = "services.auto_start"

func readAutoStart(ctx context.Context, q rowQuerier) (bool, error) {
	var value string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", autoStartKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch value {
	case "true", "false":
		return value == "true", nil
	default:
		return false, errors.New("invalid auto-start setting, run zai disable auto-start to reset it")
	}
}

func (m *Manager) AutoStart(ctx context.Context) (bool, error) {
	return readAutoStart(ctx, m.db)
}

func (m *Manager) SetAutoStart(ctx context.Context, enabled bool) error {
	_, err := m.db.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, autoStartKey, strconv.FormatBool(enabled))
	return err
}
