package manager

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"time"

	"zss.local/zai/internal/manager/provider"
)

type FailureReport struct {
	Token  string
	Kind   string
	Family string
	Hold   time.Duration
}

type FailureOutcome struct {
	SwitchEvaluation
	Kind      string     `json:"kind"`
	Family    string     `json:"family"`
	Recorded  bool       `json:"recorded"`
	HoldUntil *time.Time `json:"hold_until,omitempty"`
}

// ReportFailure records a local caller's explicit quota or authentication
// rejection. The activation, credential and report order are verified in
// the same transaction that records the rejection and selects a replacement.
func (m *Manager) ReportFailure(ctx context.Context, report FailureReport) (FailureOutcome, error) {
	w, worker := m.provider.(provider.Worker)
	useSelectedFamily := worker && report.Family == ""
	if report.Family == "" {
		report.Family = quotaFamilies(m.provider).Primary
	}
	out := FailureOutcome{Kind: report.Kind, Family: report.Family}
	if m.db == nil {
		return out, errors.New("a writable catalog is required")
	}
	if (report.Kind != "quota" && report.Kind != "auth") || report.Hold < 0 {
		return out, errors.New("report quota or auth with a non-negative hold")
	}
	adapter, err := m.familyAdapter(report.Family)
	if err != nil {
		return out, err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	r, activation, relay, err := m.failureSelection(ctx, tx)
	if err != nil {
		if worker {
			out.Reason = workerFailureReason(err)
		}
		return out, err
	}
	if useSelectedFamily {
		report.Family = r.PrimaryFamily()
		out.Family = report.Family
	}
	out.Active, out.ActiveID = r.Name, r.ID
	now := time.Now().UTC()
	issued, valid := m.validFailureBinding(report.Token, r, activation, relay, now)
	if !r.Enabled || !valid {
		out.Reason = "observation_changed"
		return out, ErrUsageDiscarded
	}
	replayKey := m.provider.ID() + ".last_external_failure"
	var last int64
	if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", replayKey).Scan(&last); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if issued.UnixNano() <= last {
		out.Reason = "observation_changed"
		return out, ErrUsageDiscarded
	}
	policy, err := m.readPolicy(tx)
	if err != nil {
		return out, err
	}
	if err := r.saveObservation(tx); err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, replayKey, issued.UnixNano()); err != nil {
		return out, err
	}
	hold, err := m.recordExternalFailure(ctx, tx, &r, report, now)
	if err != nil {
		return out, err
	}
	commit := func() error {
		if worker {
			if err := m.withVerifiedWorker(ctx, tx, w, r, tx.Commit); err != nil {
				out.Reason = workerFailureReason(err)
				return err
			}
		} else {
			lock, err := m.lockFailureSource(r)
			if err != nil {
				out.Reason = "observation_changed"
				return err
			}
			defer lock.Close()
			if err := tx.Commit(); err != nil {
				return err
			}
		}
		out.Recorded, out.HoldUntil = true, hold
		return nil
	}

	switch {
	case policy.Mode != "auto":
		out.Reason = "manual_mode"
	case report.Kind == "quota" && policy.QuotaPaused:
		out.Reason = "quota_paused"
	case worker && report.Kind == "quota" && policy.Pools != "" && !policy.includesPool(report.Family):
		// An explicit report may still place its family on hold. It
		// cannot change the active profile for an unrelated pool.
		out.Reason = "family_unselected"
	case report.Kind == "auth" && !policy.InvalidAuth:
		out.Reason = "invalid_auth_disabled"
	case r.busy(now):
		out.Reason = "check_running"
	}
	if out.Reason != "" {
		err := commit()
		return out, err
	}
	route := familyRoute{adapter: adapter, policy: policy, family: report.Family, relay: relay}
	requireProxy, err := m.standbyNeedsProxy(ctx, tx, r.ID, policy)
	if err != nil {
		return out, err
	}
	next, err := m.chooseFamilyStandby(ctx, tx, r.Name, "", route, requireProxy)
	if err != nil {
		return out, err
	}
	if next.ID == "" {
		out.Reason = "no_standby"
		err := commit()
		return out, err
	}
	if _, err := tx.ExecContext(ctx, "SAVEPOINT external_failure_switch"); err != nil {
		return out, err
	}
	// Worker route activation revalidates both snapshots under its exclusive
	// turn lock. Shared-home and HTTPS relay activations lock the source file.
	opts := activationOptions{route: &route, relayOnly: relay}
	if !worker {
		opts.source = &r
	}
	err = m.activate(ctx, tx, &next, "external_"+report.Kind, opts)
	if err != nil && !errors.Is(err, ErrSwitchRestartFailed) {
		if worker && (errors.Is(err, provider.ErrWorkerBusy) || errors.Is(err, errCredentialConflict)) {
			out.Reason = workerFailureReason(err)
			if errors.Is(err, errCredentialConflict) {
				return out, ErrUsageDiscarded
			}
			return out, err
		}
		if errors.Is(err, ErrUsageDiscarded) {
			out.Reason = "observation_changed"
			return out, err
		}
		if _, rollbackErr := tx.Exec("ROLLBACK TO external_failure_switch"); rollbackErr != nil {
			return out, errors.Join(err, rollbackErr)
		}
		out.Reason = "switch_blocked"
		commitErr := commit()
		return out, errors.Join(err, commitErr)
	}
	out.Reason, out.Switched = report.Kind, true
	out.Previous, out.PreviousID = r.Name, r.ID
	out.Active, out.ActiveID = next.Name, next.ID
	out.Recorded, out.HoldUntil, out.RestartFailed = true, hold, err != nil
	return out, err
}

func workerFailureReason(err error) string {
	switch {
	case errors.Is(err, provider.ErrWorkerBusy):
		return "worker_busy"
	case errors.Is(err, ErrProfileBusy):
		return "check_running"
	default:
		return "observation_changed"
	}
}

func (m *Manager) lockFailureSource(r record) (io.Closer, error) {
	adapter, ok := m.provider.(provider.CredentialLocker)
	if !ok {
		return nil, errors.New("credential coordination is unsupported")
	}
	lock, err := adapter.LockCredentials(r.home)
	if err != nil {
		return nil, err
	}
	if _, err := m.validatedSnapshot(r); err != nil {
		lock.Close()
		return nil, ErrUsageDiscarded
	}
	return lock, nil
}

func (m *Manager) recordExternalFailure(ctx context.Context, tx *sql.Tx, r *record, report FailureReport, now time.Time) (*time.Time, error) {
	until := now.Add(report.Hold)
	if report.Kind == "quota" {
		if report.Hold == 0 {
			return nil, nil
		}
		// The other family can still be ready. Keep the measured quota and
		// latest live check, and respect any longer hold already in effect.
		if prior := r.FamilyHolds[report.Family]; prior.After(until) {
			until = prior
		}
		return &until, writeFamilyHold(ctx, tx, r.ID, report.Family, until)
	}
	rejection := UsageResult{Health: "auth_required"}
	if _, worker := m.provider.(provider.Worker); !worker {
		rejection.HTTPStatus = 401
	}
	if r.Live != nil {
		rejection.RetryAt = r.Live.RetryAt
	}
	if err := saveUsage(tx, nil, r, rejection, now); err != nil {
		return nil, err
	}
	if report.Hold == 0 {
		return nil, nil
	}
	if r.CooldownUntil != nil && r.CooldownUntil.After(until) {
		until = *r.CooldownUntil
	}
	_, err := tx.ExecContext(ctx, "UPDATE profiles SET cooldown_until=? WHERE id=?", until, r.ID)
	return &until, err
}
