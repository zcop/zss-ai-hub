package manager

import (
	"context"
	"database/sql"
	"errors"
)

func proxyDefault(ctx context.Context, q rowQuerier, provider string) (string, error) {
	var mode string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", provider+".proxy_default").Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return "direct", nil
	}
	if err != nil {
		return "", err
	}
	if mode != "direct" && mode != "auto-fill" && mode != "dynamic" {
		return "", errInvalidProxyAssignment
	}
	return mode, nil
}

// ProxyDefault controls enrollment of new profiles. Changing it leaves
// existing assignments in place, including the position in the auto-fill queue.
func (m *Manager) ProxyDefault(ctx context.Context, mode string) (string, error) {
	if mode == "" {
		if m.db == nil {
			return "direct", ctx.Err()
		}
		return proxyDefault(ctx, m.db, m.provider.ID())
	}
	if err := m.setProxyDefault(ctx, "", mode); err != nil {
		return "", err
	}
	return mode, nil
}

// ChangeProxyDefault only updates the default the user reviewed. Profiles
// already in the catalog retain their individual assignments.
func (m *Manager) ChangeProxyDefault(ctx context.Context, expected, mode string) error {
	if expected == "" {
		return ErrProxyConflict
	}
	return m.setProxyDefault(ctx, expected, mode)
}

func (m *Manager) setProxyDefault(ctx context.Context, expected, mode string) error {
	if mode != "direct" && mode != "auto-fill" && mode != "dynamic" {
		return errors.New("choose direct, auto-fill or dynamic for new profiles")
	}
	if m.db == nil {
		return errors.New("a writable catalog is required")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if expected != "" {
		current, err := proxyDefault(ctx, tx, m.provider.ID())
		if err != nil {
			return err
		}
		if current != expected {
			return ErrProxyConflict
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, m.provider.ID()+".proxy_default", mode); err != nil {
		return err
	}
	return tx.Commit()
}

func (r record) enrollInProxyPool(tx *sql.Tx) error {
	ctx := context.Background()
	mode, err := proxyDefault(ctx, tx, r.Provider)
	if err != nil || mode == "direct" {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO profile_proxy_assignments(profile_id,mode) VALUES(?,?)`, r.ID, mode); err != nil {
		return err
	}
	if mode == "auto-fill" {
		return fillProxySeats(ctx, tx)
	}
	return nil
}
