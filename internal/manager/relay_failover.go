package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// The failed request can already have produced output. Change only the
// selection for future requests, without acquiring a grant or replaying it.
// The caller validated the request binding in this same transaction.
func (m *Manager) switchAfterRelayError(ctx context.Context, tx *sql.Tx, target RelayBinding, current record) error {
	policy, err := m.readPolicy(tx)
	if err != nil {
		return errors.Join(err, tx.Commit())
	}
	reason, triggered := m.automaticTrigger(current, policy, time.Now(), true)
	if !triggered || reason != "refresh_failures" || !m.relayActive() {
		return tx.Commit()
	}
	// A workspace lookup may fail before the grant has a bound route.
	// Respect both the admission policy and the current assignment.
	requireProxy, err := m.standbyNeedsProxy(ctx, tx, current.ID, policy)
	if err != nil {
		return errors.Join(err, tx.Commit())
	}
	next, err := m.chooseRelayStandby(ctx, tx, current, policy, requireProxy || target.standbyNeedsProxy(policy))
	if err != nil || next.ID == "" {
		return errors.Join(err, tx.Commit())
	}
	// Keep the failure and its scheduled check even if activation fails.
	if _, err := tx.Exec("SAVEPOINT relay_failover"); err != nil {
		return errors.Join(err, tx.Commit())
	}
	if err := m.activate(ctx, tx, &next, reason, activationOptions{requireReady: true, relayOnly: true, source: &current}); err != nil {
		if _, rollbackErr := tx.Exec("ROLLBACK TO relay_failover"); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		return errors.Join(err, tx.Commit())
	}
	return nil // activateRelay committed both the observation and the switch.
}

func (m *Manager) chooseRelayStandby(ctx context.Context, tx *sql.Tx, current record, policy SwitchPolicy, requireProxy bool) (record, error) {
	candidates, err := m.records(tx, false)
	if err != nil {
		return record{}, err
	}
	now := time.Now()
	for i := range candidates {
		if !candidates[i].relayLoginValid(m.provider, now) {
			candidates[i].Enabled = false
		}
	}
	return m.chooseStandbyFrom(ctx, tx, candidates, current.Name, policy, "", requireProxy)
}
