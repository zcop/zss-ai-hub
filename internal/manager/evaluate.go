package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// A preview and a committed evaluation use the same trigger. Standby
// selection follows this check and revalidates credentials when applying.
func (m *Manager) automaticTrigger(r record, policy SwitchPolicy, now time.Time, relay bool) (string, bool) {
	switch {
	case r.ID == "":
		return "no_default", false
	case policy.Mode != "auto":
		return "manual_mode", false
	case !m.hasActivation(r, relay):
		// Old catalogs may have a default that was never installed.
		return "activation_required", false
	case r.busy(now):
		return "check_running", false
	}
	if reason := m.switchReason(r, policy, now, relay); reason != "" {
		return reason, true
	}
	if policy.QuotaPaused {
		return "quota_paused", false
	}
	return "no_quota_trigger", false
}

type SwitchEvaluation struct {
	Switched      bool   `json:"switched"`
	RestartFailed bool   `json:"restart_failed,omitempty"`
	Reason        string `json:"reason"`
	Active        string `json:"active,omitempty"`
	ActiveID      string `json:"active_id,omitempty"`
	Previous      string `json:"previous,omitempty"`
	PreviousID    string `json:"previous_id,omitempty"`
}

// EvaluateSwitch acts once on current cached evidence, without a live usage
// check. The decision and returned selection belong to one transaction.
func (m *Manager) EvaluateSwitch(ctx context.Context) (SwitchEvaluation, error) {
	return m.EvaluateSwitchWithOptions(ctx, SwitchOptions{})
}

func (m *Manager) EvaluateSwitchWithOptions(ctx context.Context, options SwitchOptions) (SwitchEvaluation, error) {
	return m.evaluateSwitch(ctx, false, options)
}

func (m *Manager) evaluateSwitch(ctx context.Context, afterCheck bool, options SwitchOptions) (SwitchEvaluation, error) {
	return m.evaluateSwitchForWatch(ctx, afterCheck, options, WatchTarget{})
}

func (m *Manager) evaluateSwitchForWatch(ctx context.Context, afterCheck bool, options SwitchOptions, watch WatchTarget) (SwitchEvaluation, error) {
	var result SwitchEvaluation
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if watch.ID != "" {
		if current, err := m.watchTarget(tx); err != nil || current != watch {
			return result, ErrUsageDiscarded
		}
	}
	policy, err := m.readPolicy(tx)
	// A scheduled check in manual mode needs neither the active record
	// nor a relay lease inspection. Explicit evaluations report both roles.
	if err != nil || afterCheck && policy.Mode != "auto" {
		return result, err
	}
	current, err := m.active(tx)
	if err != nil && !errors.Is(err, errNoActive) {
		return result, err
	}
	return m.applySwitchEvaluation(ctx, tx, current, policy, m.relayActive(), options, watch)
}

// Keep selection, validation and activation under the caller's transaction.
func (m *Manager) applySwitchEvaluation(ctx context.Context, tx *sql.Tx, current record, policy SwitchPolicy, relay bool, options SwitchOptions, watch WatchTarget) (SwitchEvaluation, error) {
	var result SwitchEvaluation
	result.Active, result.ActiveID = current.Name, current.ID
	reason, triggered := m.automaticTrigger(current, policy, time.Now(), relay)
	result.Reason = reason
	if !triggered {
		return result, tx.Commit()
	}
	m.observe(&current)
	if err := current.saveObservation(tx); err != nil {
		return result, err
	}
	if m.switchReason(current, policy, time.Now(), relay) != reason {
		result.Reason = "observation_changed"
		return result, tx.Commit()
	}
	requireProxy, err := m.standbyNeedsProxy(ctx, tx, current.ID, policy)
	if err != nil {
		return result, err
	}
	next, err := m.chooseStandby(ctx, tx, current.Name, policy, "", requireProxy)
	if err != nil {
		return result, err
	}
	if next.ID == "" {
		result.Reason = "no_standby"
		return result, tx.Commit()
	}
	if watch.ID != "" {
		saved, err := m.readWatchCheckpoint(ctx, tx)
		if err != nil {
			return result, err
		}
		saved.RestartRequired = true
		if err := m.writeWatchCheckpoint(ctx, tx, saved); err != nil {
			return result, err
		}
	}
	err = m.activate(ctx, tx, &next, reason, activationOptions{
		requireReady: true, relayOnly: relay, restartDaemon: options.RestartDaemon, automatic: true,
	})
	if err != nil && !errors.Is(err, ErrSwitchRestartFailed) {
		switch {
		case errors.Is(err, provider.ErrWorkerBusy):
			result.Reason = "worker_busy"
		case errors.Is(err, ErrDaemonBusy):
			result.Reason = "daemon_busy"
		case errors.Is(err, ErrDaemonMustStop):
			result.Reason = "daemon_must_stop"
		case errors.Is(err, ErrSwitchBlocked):
			result.Reason = "switch_blocked"
		}
		return result, err
	}
	// Restart errors occur after the activation was committed.
	result.Switched = true
	result.RestartFailed = err != nil
	result.Previous, result.PreviousID = current.Name, current.ID
	result.Active, result.ActiveID = next.Name, next.ID
	return result, err
}

// Re-evaluate after any usage check. A standby may become usable after
// the active profile first runs low.
func (m *Manager) evaluateAutomatic(ctx context.Context, checked *record) error {
	result, err := m.evaluateSwitch(ctx, true, SwitchOptions{})
	if errors.Is(err, provider.ErrWorkerBusy) {
		// The observation committed. Re-evaluate current evidence after the
		// turn, without retaining a target or replaying any user input.
		m.pendingWorkerSelection.Store(true)
		return nil
	}
	if result.Switched {
		checked.Active = result.ActiveID == checked.ID
	}
	return err
}
