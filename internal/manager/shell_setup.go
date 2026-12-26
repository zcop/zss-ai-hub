package manager

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// ConfigureShell serializes the first launch with an explicit enable or
// disable. A saved choice, including an opt-out, ends automatic setup for
// this shell. Repeating a file edit after an interrupted commit is safe.
func (m *Manager) ConfigureShell(ctx context.Context, shell string, automatic, enable bool, edit func() error) error {
	if shell != "bash" && shell != "zsh" {
		return errors.New("unsupported shell")
	}
	_, err := m.ConfigureShellIntegration(ctx, "shell."+shell+".enabled", automatic, enable, edit)
	return err
}

// ConfigureShellIntegration serializes an automatic or explicit shell
// integration change. The setting is separate for each integration so a user
// can disable one wrapper while leaving another enabled.
func (m *Manager) ConfigureShellIntegration(ctx context.Context, key string, automatic, enable bool, edit func() error) (bool, error) {
	if strings.TrimSpace(key) == "" || edit == nil {
		return false, errors.New("invalid shell integration")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if automatic {
		var configured bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM settings WHERE key=?)", key).Scan(&configured); err != nil || configured {
			return false, err
		}
	}
	if err := edit(); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, strconv.FormatBool(enable)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
