package manager

import (
	"context"
	"errors"
	"strconv"
)

type Features struct {
	Dashboard   bool `json:"dashboard"`
	AutoRefresh bool `json:"auto-refresh"`
	LogWatch    bool `json:"log-watch"`
	Proxy       bool `json:"proxy"`
	AutoStart   bool `json:"auto-start"`
	WeeklyStart bool `json:"weekly-start"`
}

func (m *Manager) Features(ctx context.Context) (Features, error) {
	features := Features{Dashboard: true, AutoRefresh: true, LogWatch: true, Proxy: true, WeeklyStart: true}
	if m.db == nil {
		return features, ctx.Err()
	}
	rows, err := m.db.QueryContext(ctx, `SELECT key, value FROM settings WHERE key IN
		('feature.dashboard','feature.auto-refresh','feature.log-watch','feature.proxy','feature.weekly-start',?)`, autoStartKey)
	if err != nil {
		return features, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return features, err
		}
		if value != "true" && value != "false" {
			return features, errors.New("invalid saved feature setting")
		}
		on := value == "true"
		switch key {
		case "feature.dashboard":
			features.Dashboard = on
		case "feature.auto-refresh":
			features.AutoRefresh = on
		case "feature.log-watch":
			features.LogWatch = on
		case "feature.proxy":
			features.Proxy = on
		case "feature.weekly-start":
			features.WeeklyStart = on
		case autoStartKey:
			features.AutoStart = on
		}
	}
	return features, rows.Err()
}

func (m *Manager) SetFeatures(ctx context.Context, names []string, enabled bool) error {
	changes := make(map[string]bool, len(names))
	for _, name := range names {
		changes[name] = enabled
	}
	return m.UpdateFeatures(ctx, changes)
}

// UpdateFeatures commits only the changed feature flags, including mixed
// enables and disables from a single dashboard edit, in one transaction.
func (m *Manager) UpdateFeatures(ctx context.Context, changes map[string]bool) error {
	if len(changes) == 0 {
		return errors.New("specify dashboard, auto-refresh, log-watch, proxy, weekly-start or auto-start")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for name, enabled := range changes {
		var key string
		switch name {
		case "dashboard", "auto-refresh", "log-watch", "proxy", "weekly-start":
			key = "feature." + name
		case "auto-start":
			key = autoStartKey
		default:
			return errors.New("unknown feature")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, strconv.FormatBool(enabled)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
