package manager

import (
	"context"
	"errors"
	"strconv"
)

// ConfigureShell serializes the first launch with an explicit enable or
// disable. A saved choice, including an opt-out, ends automatic setup for
// this shell. Repeating a file edit after an interrupted commit is safe.
func (m *Manager) ConfigureShell(ctx context.Context, shell string, automatic, enable bool, edit func() error) error {
	if shell != "bash" && shell != "zsh" {
		return errors.New("unsupported shell")
	}
	key := "shell." + shell + ".enabled"
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if automatic {
		var configured bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM settings WHERE key=?)", key).Scan(&configured); err != nil || configured {
			return err
		}
	}
	if err := edit(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, strconv.FormatBool(enable)); err != nil {
		return err
	}
	return tx.Commit()
}
