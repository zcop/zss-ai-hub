package manager

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type WatchCheckpoint struct {
	Target          WatchTarget   `json:"target"`
	Positions       []LogPosition `json:"positions,omitempty"`
	RestartRequired bool          `json:"restart_required,omitempty"`
}

func (m *Manager) ReadWatchCheckpoint(ctx context.Context) (WatchCheckpoint, error) {
	if m.db == nil {
		return WatchCheckpoint{}, ctx.Err()
	}
	return m.readWatchCheckpoint(ctx, m.db)
}

func (m *Manager) readWatchCheckpoint(ctx context.Context, q rowQuerier) (WatchCheckpoint, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", m.provider.ID()+".log_watch").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return WatchCheckpoint{}, nil
	}
	if err != nil {
		return WatchCheckpoint{}, err
	}
	var saved WatchCheckpoint
	if len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &saved) != nil {
		return WatchCheckpoint{}, errors.New("invalid saved quota log cursor")
	}
	return saved, nil
}

func (m *Manager) SaveWatchCheckpoint(ctx context.Context, target WatchTarget, positions []LogPosition) (WatchCheckpoint, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return WatchCheckpoint{}, err
	}
	defer tx.Rollback()
	saved, err := m.readWatchCheckpoint(ctx, tx)
	if err != nil {
		return saved, err
	}
	current, err := m.watchTarget(tx)
	if err != nil {
		return saved, err
	}
	if current != target {
		return saved, nil
	}
	saved.Target, saved.Positions = target, positions
	if err := m.writeWatchCheckpoint(ctx, tx, saved); err != nil {
		return saved, err
	}
	return saved, tx.Commit()
}

func (m *Manager) AcknowledgeWatchRestart(ctx context.Context) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	saved, err := m.readWatchCheckpoint(ctx, tx)
	if err != nil || !saved.RestartRequired {
		return err
	}
	saved.RestartRequired = false
	if err := m.writeWatchCheckpoint(ctx, tx, saved); err != nil {
		return err
	}
	return tx.Commit()
}

func (m *Manager) writeWatchCheckpoint(ctx context.Context, tx *sql.Tx, saved WatchCheckpoint) error {
	raw, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, m.provider.ID()+".log_watch", raw)
	return err
}
