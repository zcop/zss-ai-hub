package manager

import (
	"context"
	"database/sql"
	"errors"
)

type SwitchStatus struct {
	Active          string       `json:"active,omitempty"`
	ActiveID        string       `json:"active_id,omitempty"`
	Owner           string       `json:"working_owner,omitempty"`
	Activation      int64        `json:"activation"`
	Pending         bool         `json:"recovery_pending"`
	RestartRequired bool         `json:"restart_required"`
	LastSwitch      *SwitchEvent `json:"last_switch,omitempty"`
}

// SwitchStatus reports committed selection and recovery state without opening
// credentials, probing the daemon or attempting recovery.
func (m *Manager) SwitchStatus(ctx context.Context) (SwitchStatus, error) {
	var state SwitchStatus
	state.Pending = errors.Is(m.checkPendingSwitch(), errPendingSwitch)
	if m.db == nil {
		return state, ctx.Err()
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return state, err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version < 2 {
		return state, err
	}
	err = tx.QueryRowContext(ctx, `SELECT p.name,p.id FROM active_profiles a JOIN profiles p ON p.id=a.profile_id
		WHERE a.provider=?`, m.provider.ID()).Scan(&state.Active, &state.ActiveID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return state, err
	}
	if version >= 5 {
		err = tx.QueryRowContext(ctx, `SELECT p.name FROM working_homes w JOIN profiles p ON p.id=w.profile_id
		WHERE w.provider=?`, m.provider.ID()).Scan(&state.Owner)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return state, err
		}
	}
	events, err := m.switchEvents(ctx, tx, version, 1)
	if err != nil {
		return state, err
	}
	if len(events) > 0 {
		state.LastSwitch, state.Activation = &events[0], events[0].ToActivationID
	}
	checkpoint, err := m.readWatchCheckpoint(ctx, tx)
	if err != nil {
		return state, err
	}
	state.RestartRequired = checkpoint.RestartRequired
	return state, ctx.Err()
}
