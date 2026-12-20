package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/proxy"
)

// ResumeRelay runs once with the worker lease held, before admitting clients.
// A stop restores the standalone selection, which can be empty. Only that
// exact transition can be reversed. A newer choice or disable takes priority.
func (m *Manager) ResumeRelay(ctx context.Context) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(ctx, `SELECT previous_id FROM switch_history
		WHERE provider=?1 AND id=(SELECT max(id) FROM switch_history WHERE provider=?1)
		AND reason='relay_stopped' AND profile_id IS NULL AND previous_id IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM active_profiles WHERE provider=?1)`, m.provider.ID()).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := m.checkPendingSwitch(); err != nil {
		return err
	}
	r, err := m.lookupID(tx, previous)
	if errors.Is(err, ErrProfileUnavailable) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.canLaunch() != nil || r.familyHeld(r.PrimaryFamily(), time.Now()) {
		return nil
	}
	// Recovery is local. A broken login must leave the dashboard usable.
	// A same-account token rotation is accepted by the usual identity check.
	check := m.observe(&r)
	if err := r.saveObservation(tx); err != nil {
		return err
	}
	if check != nil || !r.hasRelayIdentity(m.provider) {
		return tx.Commit()
	}
	if !m.relayActive() {
		return errors.New("cannot restore a relay selection without the relay lease")
	}
	err = m.activateRelay(tx, &r, "resumed")
	if errors.Is(err, proxy.ErrProxyUnavailable) || errors.Is(err, errCredentialConflict) {
		return nil
	}
	return err
}
