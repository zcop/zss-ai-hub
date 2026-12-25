package manager

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrWorkerTurnPending   = errors.New("a previous worker turn needs acknowledgement")
	ErrWorkerTurnDuplicate = errors.New("this worker turn request was already recorded")
	ErrWorkerTurnMissing   = errors.New("worker turn record not found")
)

func validRelayTurnID(value string) bool {
	value = strings.TrimSpace(value)
	u, err := uuid.Parse(value)
	return err == nil && u != uuid.Nil && u.String() == value
}

// BeginWorkerTurn records the point immediately before a native worker can
// receive a prompt. It rejects an existing request and any unacknowledged turn
// in the same frontend session. Only metadata is persisted.
func (m *Manager) BeginWorkerTurn(ctx context.Context, session, request string, target WorkerTarget) error {
	if !validRelayTurnID(session) || !validRelayTurnID(request) || target.ID == "" {
		return ErrWorkerTurnMissing
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	err = tx.QueryRowContext(ctx, `SELECT state FROM relay_turns
		WHERE provider=? AND session_id=? AND request_id=?`, m.provider.ID(), session, request).Scan(&state)
	if err == nil {
		if state == "acknowledged" {
			return ErrWorkerTurnDuplicate
		}
		return ErrWorkerTurnPending
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var open int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM relay_turns
		WHERE provider=? AND session_id=? AND state<>?`, m.provider.ID(), session, "acknowledged").Scan(&open); err != nil {
		return err
	}
	if open != 0 {
		return ErrWorkerTurnPending
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO relay_turns
		(provider,session_id,request_id,profile_id,activation,state,started_at)
		VALUES(?,?,?,?,?,?,?)`, m.provider.ID(), session, request, target.ID, target.Activation, "pending", time.Now().UTC())
	if err != nil {
		return err
	}
	return tx.Commit()
}

// CompleteWorkerTurn records a validated native result before the relay writes
// it to the frontend. The row remains unacknowledged until that write succeeds.
func (m *Manager) CompleteWorkerTurn(ctx context.Context, session, request, backend string) error {
	if !validRelayTurnID(session) || !validRelayTurnID(request) {
		return ErrWorkerTurnMissing
	}
	if backend != "" && !validRelayTurnID(backend) {
		return ErrWorkerTurnMissing
	}
	result, err := m.db.ExecContext(ctx, `UPDATE relay_turns SET state='completed',
		backend_id=?, completed_at=? WHERE provider=? AND session_id=? AND request_id=? AND state='pending'`,
		backend, time.Now().UTC(), m.provider.ID(), session, request)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrWorkerTurnMissing
	}
	return nil
}

// AbortWorkerTurn clears a turn that failed before the native process could
// receive its prompt. This is only for validated pre-delivery failures such as
// missing history or a worker that could not start.
func (m *Manager) AbortWorkerTurn(ctx context.Context, session, request string) error {
	if !validRelayTurnID(session) || !validRelayTurnID(request) {
		return ErrWorkerTurnMissing
	}
	result, err := m.db.ExecContext(ctx, `UPDATE relay_turns SET state='acknowledged',
		acknowledged_at=? WHERE provider=? AND session_id=? AND request_id=? AND state='pending'`,
		time.Now().UTC(), m.provider.ID(), session, request)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrWorkerTurnMissing
	}
	return nil
}

// AcknowledgeWorkerTurn clears the oldest unresolved turn for a frontend.
// This is an explicit user action after reviewing an uncertain result.
func (m *Manager) AcknowledgeWorkerTurn(ctx context.Context, session string) error {
	if !validRelayTurnID(session) {
		return ErrWorkerTurnMissing
	}
	result, err := m.db.ExecContext(ctx, `UPDATE relay_turns SET state='acknowledged',
		acknowledged_at=? WHERE provider=? AND session_id=? AND state<> 'acknowledged'
		AND started_at=(SELECT MIN(started_at) FROM relay_turns WHERE provider=? AND session_id=? AND state<>'acknowledged')`,
		time.Now().UTC(), m.provider.ID(), session, m.provider.ID(), session)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrWorkerTurnMissing
	}
	return nil
}

// WorkerConversation returns the last native worker conversation recorded for
// a frontend session. The value is metadata only and is used to resume a
// private provider history after the relay process restarts.
func (m *Manager) WorkerConversation(ctx context.Context, session string) (string, error) {
	if !validRelayTurnID(session) {
		return "", ErrWorkerTurnMissing
	}
	var backend string
	err := m.db.QueryRowContext(ctx, `SELECT backend_id FROM relay_turns
		WHERE provider=? AND session_id=? AND backend_id<>''
		ORDER BY COALESCE(completed_at, started_at) DESC LIMIT 1`,
		m.provider.ID(), session).Scan(&backend)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !validRelayTurnID(backend) {
		return "", ErrWorkerTurnMissing
	}
	return backend, nil
}
