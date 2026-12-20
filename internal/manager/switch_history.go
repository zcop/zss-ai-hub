package manager

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"
)

// From and To keep the current catalog names for existing API consumers.
// The snapshots identify the labels at the time of a switch, even after a
// profile is renamed and another profile takes its original name.
type SwitchEvent struct {
	At               time.Time `json:"at"`
	From             string    `json:"from,omitempty"`
	To               string    `json:"to,omitempty"`
	Reason           string    `json:"reason"`
	FromNameAtSwitch string    `json:"from_name_at_switch,omitempty"`
	ToNameAtSwitch   string    `json:"to_name_at_switch,omitempty"`
	FromProfileID    string    `json:"from_profile_id,omitempty"`
	ToProfileID      string    `json:"to_profile_id,omitempty"`
	FromActivationID int64     `json:"from_activation_id,omitempty"`
	ToActivationID   int64     `json:"to_activation_id"`
}

func (e SwitchEvent) NamesAtSwitch() (string, string) {
	return cmp.Or(e.FromNameAtSwitch, e.From), cmp.Or(e.ToNameAtSwitch, e.To)
}

func (m *Manager) SwitchHistory(ctx context.Context) ([]SwitchEvent, error) {
	return m.LimitedSwitchHistory(ctx, 50)
}

func (m *Manager) LimitedSwitchHistory(ctx context.Context, limit int) ([]SwitchEvent, error) {
	if limit < 1 || limit > 1000 {
		return nil, errors.New("switch history limit must be from 1 to 1000")
	}
	if m.db == nil {
		return []SwitchEvent{}, ctx.Err()
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return m.readSwitchHistory(ctx, tx, limit)
}

func (m *Manager) readSwitchHistory(ctx context.Context, tx *sql.Tx, limit int) ([]SwitchEvent, error) {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	return m.switchEvents(ctx, tx, version, limit)
}

func (m *Manager) switchEvents(ctx context.Context, tx *sql.Tx, version, limit int) ([]SwitchEvent, error) {
	events := []SwitchEvent{}
	if version < 2 {
		return events, nil
	}
	names := "'',''"
	if version >= 11 {
		names = "COALESCE(h.previous_name,''),COALESCE(h.profile_name,'')"
	}
	// Activation IDs are catalog switch IDs. Another provider can have
	// events between two successive activations, including at a page edge.
	rows, err := tx.QueryContext(ctx, `SELECT h.switched_at,COALESCE(src.name,''),COALESCE(dst.name,''),h.reason,
		COALESCE(h.previous_id,''),COALESCE(h.profile_id,''),COALESCE(prior.id,0),h.id,`+names+`
		FROM switch_history h
		LEFT JOIN profiles src ON src.id=h.previous_id
		LEFT JOIN profiles dst ON dst.id=h.profile_id
		LEFT JOIN switch_history prior ON prior.profile_id=h.previous_id AND prior.id=(
			SELECT max(id) FROM switch_history WHERE provider=h.provider AND id<h.id)
		WHERE h.provider=? ORDER BY h.id DESC LIMIT ?`, m.provider.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e SwitchEvent
		if err := rows.Scan(&e.At, &e.From, &e.To, &e.Reason, &e.FromProfileID, &e.ToProfileID,
			&e.FromActivationID, &e.ToActivationID, &e.FromNameAtSwitch, &e.ToNameAtSwitch); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}
