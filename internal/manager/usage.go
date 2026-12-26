package manager

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

type usageOptions struct {
	admit        func(*sql.Tx, record) error
	evaluate     bool
	refillRoute  *proxy.Route
	resetStarted time.Time
	watch        WatchTarget
	active       bool
	appServer    bool
}

type usageJob struct {
	usageOptions
	record        record
	previousQuota *Quota
	raw           []byte
	token         string
	started       time.Time
	routeHealth   string
	egress        proxy.Route
}

// RefreshDue performs at most one live check per tick. Unchecked and overdue
// profiles in the catalog remain eligible even when their last check failed.
func (m *Manager) RefreshDue(ctx context.Context) (bool, error) {
	_, ran, err := m.RefreshDueProfile(ctx)
	return ran, err
}

// RefreshDueProfile is the same scheduled check with its profile result
// included for callers that need to report which account was checked.
func (m *Manager) RefreshDueProfile(ctx context.Context) (Profile, bool, error) {
	features, err := m.Features(ctx)
	if err != nil || !features.AutoRefresh {
		return Profile{}, false, err
	}
	return m.refresh(ctx, "", "", usageOptions{evaluate: true})
}

// CheckUsage and CheckUsageByID store the same health and quota observations
// as a normal refresh, without invoking automatic profile selection.
func (m *Manager) CheckUsage(ctx context.Context, name string) (Profile, error) {
	return m.usageByName(ctx, name, usageOptions{})
}

func (m *Manager) CheckUsageByID(ctx context.Context, id string) (Profile, error) {
	return m.usageByID(ctx, id, usageOptions{})
}

func (m *Manager) RefreshUsage(ctx context.Context, name string) (Profile, error) {
	return m.usageByName(ctx, name, usageOptions{evaluate: true})
}

func (m *Manager) usageByName(ctx context.Context, name string, options usageOptions) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	p, _, err := m.refresh(ctx, name, "", options)
	return p, err
}

// RefreshUsageByID checks the profile the user selected even if its name
// has since changed or another profile has taken the original name.
func (m *Manager) RefreshUsageByID(ctx context.Context, id string) (Profile, error) {
	return m.usageByID(ctx, id, usageOptions{evaluate: true})
}

func (m *Manager) usageByID(ctx context.Context, id string, options usageOptions) (Profile, error) {
	if id == "" {
		return Profile{}, ErrProfileUnavailable
	}
	p, _, err := m.refresh(ctx, "", id, options)
	return p, err
}

// A short lease serializes refreshes across processes. No catalog lock spans
// a provider request. All network work has a deadline shorter than the lease.
func (m *Manager) refresh(ctx context.Context, name, id string, options usageOptions) (Profile, bool, error) {
	adapter, ok := m.provider.(provider.QuotaSelector)
	native, homeBased := m.provider.(provider.HomeUsage)
	raw, hasRaw := m.provider.(provider.Usage)
	if !ok || !homeBased && !hasRaw {
		return Profile{}, false, errors.New("this provider does not support live usage checks")
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	var check func(context.Context, []byte) (UsageResult, error)
	if hasRaw {
		check = raw.CheckUsage
	}
	if options.appServer {
		server, ok := m.provider.(provider.AppServerUsage)
		if !ok {
			return Profile{}, false, errors.New("isolated app-server usage checks are unsupported")
		}
		check = server.CheckAppServerUsage
	}
	admit := options.admit
	if options.watch.ID != "" {
		admit = func(tx *sql.Tx, r record) error {
			if current, err := m.watchTarget(tx); err != nil || current != options.watch {
				return ErrUsageDiscarded
			}
			if !r.weeklyDeferral(time.Now()).IsZero() {
				return errWeeklyQuotaDepleted
			}
			if r.Live != nil && (time.Since(r.Live.CheckedAt) < time.Minute || r.Live.RetryAt != nil && r.Live.RetryAt.After(time.Now())) {
				return ErrProfileBusy
			}
			return nil
		}
	}
	var route proxy.Route
	var routeErr error
	job, err := m.claimUsageForProfile(ctx, name, id, options.active, func(tx *sql.Tx, r record) error {
		if admit != nil {
			if err := admit(tx, r); err != nil {
				return err
			}
		}
		if options.refillRoute != nil {
			// A fresh lease must not move the verification to a different
			// proxy or permit a direct fallback after a routed redemption.
			route = *options.refillRoute
			if current, err := m.proxyRouteCurrent(ctx, tx, route); err != nil || !current || route.ProfileID != r.ID {
				return ErrRefillRoute
			}
		} else {
			route, routeErr = m.proxyRoute(ctx, tx, r.ID)
		}
		if (homeBased || options.appServer) && (route.Proxy != nil || errors.Is(routeErr, proxy.ErrProxyUnavailable)) {
			return errProxyNativeOperation
		}
		if routeErr != nil && !errors.Is(routeErr, proxy.ErrProxyUnavailable) {
			return routeErr
		}
		return nil
	})
	if err != nil || job == nil {
		return Profile{}, false, err
	}
	defer m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", job.record.ID, job.token)
	job.usageOptions = options
	job.egress = route
	for attempt := 0; ; attempt++ {
		job.started = time.Now().UTC()
		result := UsageResult{Health: "local_error"}
		switch {
		case routeErr != nil:
			result.Health = "proxy_error"
		case job.raw != nil:
			if route.Proxy != nil {
				result, err = m.routedUsage(ctx, job.raw, route)
			} else if homeBased {
				result, err = native.CheckHomeUsage(ctx, job.record.home, job.raw)
			} else {
				result, err = check(ctx, job.raw)
			}
			if ctx.Err() != nil {
				return Profile{}, true, ctx.Err()
			}
			if route.Proxy != nil && err != nil {
				result = UsageResult{Health: "proxy_error"}
			} else if err != nil && (result.Health == "network_error" || proxy.ConnectionLost(err)) {
				result = UsageResult{Health: "network_error"}
			} else if err != nil {
				result = UsageResult{Health: "error"}
			}
			if attempt == 0 && route.Proxy == nil && result.Health == "auth_required" && len(job.record.identity) > 0 {
				// If the client has already rotated the file, just use that rotation.
				// Otherwise ask the official client to renew its own grant once.
				if refresher, ok := adapter.(provider.SessionRefresher); ok && m.unchanged(job.record, job.raw) == nil && m.jobActive(ctx, job) {
					if err := refresher.RefreshSession(ctx, job.record.home, job.raw); err != nil {
						result.Health = "refresh_failed"
					}
				}
			}
		}
		job.routeHealth = ""
		if result.Health == "ready" && m.relayActive() {
			job.routeHealth = m.verifyRoute(ctx, job)
		}
		retry, err := m.finishUsage(ctx, adapter, job, result, attempt == 0)
		if err != nil {
			return Profile{}, true, err
		}
		if !retry {
			break
		}
	}
	if job.evaluate && job.watch.ID == "" {
		if err := m.evaluateAutomatic(ctx, &job.record); err != nil {
			return Profile{}, true, err
		}
	}
	return job.record.display(), true, nil
}

func (m *Manager) finishUsage(ctx context.Context, adapter provider.QuotaSelector, job *usageJob, result UsageResult, canRetry bool) (bool, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	r, err := scanRecord(m.provider, tx.QueryRow(profileQuery+` AND p.id=? AND p.enabled=1 AND p.removed_at IS NULL AND
		j.job_id=? AND j.cancelled=0 AND julianday(j.expires_at)>julianday(?)`, m.provider.ID(), job.record.ID, job.token, time.Now().UTC()))
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrUsageDiscarded
	}
	if err != nil {
		return false, err
	}
	raw, checkErr := m.inspect(&r)
	if err := r.saveObservation(tx); err != nil {
		return false, err
	}
	_, homeBased := adapter.(provider.HomeUsage)
	changed := !bytes.Equal(raw, job.raw)
	prior := job.record.Live
	job.record, job.raw = r, raw
	switch {
	case checkErr != nil:
		result = UsageResult{Health: "local_error"}
	case changed && homeBased && len(r.identity) > 0:
	// inspect already rejected any change in account or authentication mode.
	case changed && canRetry:
		return true, tx.Commit()
	case changed:
		result = UsageResult{Health: "credentials_rotated"}
	}
	now := time.Now().UTC()
	// A future-dated observation already present at admission can be
	// replaced after a clock rollback. A concurrent failure still wins.
	if r.Live != nil && r.Live.CheckedAt.After(job.started) &&
		(prior == nil || !prior.CheckedAt.Equal(r.Live.CheckedAt)) {
		return false, ErrUsageDiscarded
	}
	if r.Relay != nil && r.Relay.CheckedAt.After(now) {
		if _, err := tx.Exec("DELETE FROM relay_checks WHERE profile_id=?", r.ID); err != nil {
			return false, err
		}
		r.Relay, job.record.Relay = nil, nil
	}
	switch {
	case (result.Health == "network_error" || result.Health == "proxy_error" || result.Health == "timeout") && r.keepHealthOnDisconnect(now):
		err = job.record.deferDisconnectedCheck(tx, now)
	case result.Health == "ready" && (job.routeHealth == "proxy_error" || job.routeHealth == "network_error") && m.relayActive():
		if err = saveQuota(tx, adapter, &job.record, result, now); err != nil {
			return false, err
		}
		// Egress failure is separate from the login or a recorded model rejection.
		if !r.relayWaiting(now) && !r.relayQuotaBlocked(now) {
			err = saveUsage(tx, nil, &job.record, UsageResult{Health: job.routeHealth}, now)
		}
	case result.Health == "ready" && job.routeHealth == "route_error" && m.relayActive():
		if err = saveQuota(tx, adapter, &job.record, result, now); err != nil {
			return false, err
		}
		fail := UsageResult{Health: "route_error"}
		if r.Live != nil && r.Live.RetryAt != nil && r.Live.RetryAt.After(now) {
			fail.RetryAt = r.Live.RetryAt
		}
		if err = saveRelay(tx, &job.record, fail, now); err != nil {
			return false, err
		}
		err = saveUsage(tx, nil, &job.record, fail, now)
	case result.Health == "ready" && r.relayWaiting(now) && m.relayActive() && !job.refillClearsLimit(adapter, result, now):
		// A quota read alone does not clear the model endpoint's retry deadline.
		err = saveQuota(tx, adapter, &job.record, result, now)
	default:
		err = saveUsage(tx, adapter, &job.record, result, now)
	}
	if err != nil {
		return false, err
	}
	if err := job.record.finishWorkerCheck(tx, job.started, now); err != nil {
		return false, err
	}
	if result.Health == "ready" && job.refillRoute == nil {
		if err := job.record.observeWeeklyReset(tx, job.previousQuota, now); err != nil {
			return false, err
		}
		if err := job.record.updateWeeklyCountdown(tx, job.previousQuota, now); err != nil {
			return false, err
		}
	}
	// Release in the same transaction so this result can be selected
	// without allowing other in-flight checks to provide stale candidates.
	if _, err := tx.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", r.ID, job.token); err != nil {
		return false, err
	}
	job.record.busyUntil = nil
	// A busy daemon must never roll back a successful quota reading.
	return false, tx.Commit()
}
