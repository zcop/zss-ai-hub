package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

// RelayBinding identifies the login used to send a single request. The
// worker can return it without including the access token or workspace.
type RelayBinding struct {
	ID                string
	digest            []byte
	activation        int64
	quotaRetryAllowed bool
	authRetryAllowed  bool
	gatewayThreshold  int
	profileFailover   bool
	proxyRequired     bool
	egress            proxy.Route
	limitReason       LimitReason
	limitResetAt      *time.Time
}

func (g RelayGrant) Binding() RelayBinding {
	return RelayBinding{ID: g.ProfileID, digest: g.digest, activation: g.activation, quotaRetryAllowed: g.quotaRetryAllowed,
		authRetryAllowed: g.authRetryAllowed, gatewayThreshold: g.gatewayThreshold, profileFailover: g.profileFailover,
		proxyRequired: g.egress.Proxy != nil || g.egress.DirectFallback, egress: g.egress}
}

// A request admitted under strict routing keeps that protection even if
// policy changes before the upstream responds. Tightening policy is immediate.
func (b RelayBinding) standbyNeedsProxy(policy SwitchPolicy) bool {
	return b.proxyRequired && (!b.profileFailover || policy.ProxyFailover != ProxyFailoverProfile)
}
func (RelayBinding) String() string   { return "[private relay binding]" }
func (RelayBinding) GoString() string { return "[private relay binding]" }

// AllowsQuotaRetry reports the policy at admission. The manager checks the
// current policy again before probing or switching.
func (b RelayBinding) AllowsQuotaRetry() bool { return b.quotaRetryAllowed }

// AllowsGatewayRetry applies to a real HTTP response before any streaming.
func (b RelayBinding) AllowsGatewayRetry(status int) bool {
	return b.gatewayThreshold > 0 && (status == 502 || status == 503 || status == 504)
}

// WithLimit attaches only the normalized explanation to this attempt.
// A replacement grant always has its own binding.
func (b RelayBinding) WithLimit(limit RelayLimitEvidence) RelayBinding {
	b.limitReason, b.limitResetAt = limit.Reason, limit.ResetAt
	return b
}

func (b RelayBinding) validRequestStart(started time.Time) bool {
	return b.ID != "" && len(b.digest) != 0 && !started.IsZero() && !started.After(time.Now())
}

type RelayCheck struct {
	Health     string    `json:"health"`
	HTTPStatus int       `json:"http_status,omitempty"`
	CheckedAt  time.Time `json:"checked_at"`
}

// A transport failure can schedule a check but cannot authorize a switch.
// A bad request (400) tells us nothing about this login.
func relayHealth(status int) string {
	switch {
	case status >= 200 && status < 300:
		return "ok"
	case status == 0:
		return "network_error"
	case status == 401:
		return "auth_required"
	case status == 403:
		return "forbidden"
	case status == 429:
		return "rate_limited"
	case status >= 500 && status < 600:
		return "unavailable"
	default:
		return ""
	}
}

func (m *Manager) ReportRelay(ctx context.Context, target RelayBinding, status int, started time.Time, retry *time.Time) error {
	health := relayHealth(status)
	if health == "" {
		return nil
	}
	if len(target.digest) == 0 || started.IsZero() {
		return ErrUsageDiscarded
	}
	result := UsageResult{Health: health, HTTPStatus: status, RetryAt: retry}
	if status == 429 {
		result.LimitReason, result.LimitResetAt = target.limitReason, target.limitResetAt
	}
	return m.recordRelay(ctx, target, result, started)
}

// ReportRelayQuotaRejection records a terminal 429 without authorizing replay.
func (m *Manager) ReportRelayQuotaRejection(ctx context.Context, target RelayBinding, started time.Time, retry *time.Time) error {
	if len(target.digest) == 0 || started.IsZero() {
		return ErrUsageDiscarded
	}
	return m.recordRelay(ctx, target, target.quotaRejection(retry), started)
}

func (b RelayBinding) quotaRejection(retry *time.Time) UsageResult {
	return UsageResult{Health: RelayQuotaExhausted, HTTPStatus: 429, RetryAt: retry,
		LimitReason: b.limitReason, LimitResetAt: b.limitResetAt}
}

// ReportUsageFailure is for an immediate observation by the manager.
func (m *Manager) ReportUsageFailure(ctx context.Context, id string, status int, retry *time.Time) error {
	health := relayHealth(status)
	if health == "" || health == "ok" {
		return errors.New("unsupported upstream failure status")
	}
	return m.recordRelay(ctx, RelayBinding{ID: id}, UsageResult{Health: health, HTTPStatus: status, RetryAt: retry}, time.Time{})
}

func (m *Manager) recordRelay(ctx context.Context, target RelayBinding, result UsageResult, started time.Time) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := m.active(tx)
	if err != nil {
		return err
	}
	if target.ID == "" || target.ID != r.ID || !r.Enabled {
		return ErrUsageDiscarded
	}
	if !started.IsZero() {
		activation, err := m.relayActivation(tx)
		if err != nil {
			return err
		}
		if !target.accepts(r, activation, started) {
			return ErrUsageDiscarded
		}
	}
	if result.Health == "network_error" && r.keepHealthOnDisconnect(time.Now()) {
		return tx.Commit()
	}
	if err := saveRelayResult(tx, &r, result); err != nil {
		return err
	}
	// A quota error inside a stream cannot be replayed. Select the standby
	// now so the next user turn does not have to wait for a monitor tick.
	streamLimit := result.Health == RelayQuotaExhausted && result.HTTPStatus == 0
	if result.Health != "network_error" && !started.IsZero() && (r.Relay.needsRecheck() || streamLimit) {
		return m.switchAfterRelayError(ctx, tx, target, r)
	}
	return tx.Commit()
}

func (b RelayBinding) accepts(r record, activation int64, started time.Time) bool {
	return r.Active && r.Enabled && b.ID == r.ID && b.activation == activation &&
		r.Status == "saved" && len(b.digest) != 0 && hmac.Equal(b.digest, r.digest) &&
		!started.IsZero() && (r.Live == nil || !r.Live.CheckedAt.After(started)) &&
		(r.Relay == nil || !r.Relay.CheckedAt.After(started))
}

func saveRelayResult(tx *sql.Tx, r *record, result UsageResult) error {
	now := time.Now().UTC()
	if result.Health == "ok" {
		// Only reset failures written by the previous relay observation.
		// A successful model response supplies no fresh quota or login check.
		if r.Live != nil && r.Live.ConsecutiveFailures > 0 && r.Relay != nil &&
			r.Live.CheckedAt.Equal(r.Relay.CheckedAt) {
			if _, err := tx.Exec("UPDATE live_checks SET consecutive_failures=0 WHERE profile_id=?", r.ID); err != nil {
				return err
			}
			r.Live.ConsecutiveFailures = 0
		}
		return saveRelay(tx, r, result, now)
	}
	// A burst of failures must not keep moving the first check into the
	// future. A later provider Retry-After is still applied by storeUsage.
	recheck := now.Add(5 * time.Second)
	// A past deadline would make fresh evidence immediately stale.
	if r.relayRecheckPending() && r.Live.NextCheckAt.After(now) && r.Live.NextCheckAt.Before(recheck) {
		recheck = r.Live.NextCheckAt
	}
	if err := saveRelay(tx, r, result, now); err != nil {
		return err
	}
	// Preserve the existing live health and retry schedule. The relay
	// observation carries the more specific evidence for quota policy.
	if result.Health == RelayQuotaExhausted {
		result.Health = "rate_limited"
	}
	if r.Live != nil && r.Live.RetryAt != nil && (result.RetryAt == nil || r.Live.RetryAt.After(*result.RetryAt)) {
		result.RetryAt = r.Live.RetryAt
	}
	if r.Relay.needsRecheck() {
		return storeUsage(tx, nil, r, result, now, recheck)
	}
	return saveUsage(tx, nil, r, result, now)
}

func (c *RelayCheck) needsRecheck() bool {
	if c == nil {
		return false
	}
	switch c.Health {
	case "network_error", "timeout", "unavailable", "rate_limited", "forbidden", "route_error", "error":
		return true
	}
	return false
}

// A relay failure writes both observations together. A later usage check
// replaces Live. A failed workspace verification also writes Relay, but
// its accompanying quota proves the monitor already performed the check.
func (r record) relayRecheckPending() bool {
	return r.Relay.needsRecheck() && r.Live != nil && r.Live.CheckedAt.Equal(r.Relay.CheckedAt) &&
		(r.Quota == nil || !r.Quota.ObservedAt.Equal(r.Live.CheckedAt))
}

func saveRelay(tx *sql.Tx, r *record, result UsageResult, now time.Time) error {
	r.Relay = &RelayCheck{Health: result.Health, HTTPStatus: result.HTTPStatus, CheckedAt: now}
	_, err := tx.Exec(`INSERT INTO relay_checks(profile_id,health,http_status,checked_at) VALUES(?,?,?,?)
 ON CONFLICT(profile_id) DO UPDATE SET health=excluded.health,http_status=excluded.http_status,checked_at=excluded.checked_at`, r.ID, result.Health, result.HTTPStatus, now)
	return err
}

// Verify the workspace for a healthy usage result while relay routing is
// enabled. There is no model request and no automatic replay of a failed turn.
func (m *Manager) verifyRoute(ctx context.Context, job *usageJob) string {
	adapter, ok := m.provider.(provider.Relay)
	if !ok || !job.record.hasRelayIdentity(m.provider) {
		return "route_error"
	}
	_, err := m.relayCredential(ctx, adapter, job.record, job.raw, job.egress)
	if err == nil {
		return ""
	}
	if job.egress.Proxy != nil && (proxyRequestFailed(err) || proxy.ConnectionLost(err)) {
		return "proxy_error"
	}
	if proxy.ConnectionLost(err) {
		return "network_error"
	}
	return "route_error"
}

func (r record) relayWaiting(now time.Time) bool {
	if r.Relay == nil || r.Live == nil || !r.Live.CheckedAt.Equal(r.Relay.CheckedAt) || !r.Live.NextCheckAt.After(now) {
		return false
	}
	switch r.Relay.Health {
	case "unavailable", "network_error", "rate_limited", RelayQuotaExhausted, "forbidden", "error":
		return true
	}
	return false
}

// A weekly depletion can keep a confirmed relay limit relevant for
// automatic switch recovery after the model endpoint's retry delay ends.
func (r record) relayQuotaBlocked(now time.Time) bool {
	if r.Relay == nil || r.Relay.Health != RelayQuotaExhausted || r.Live == nil ||
		!r.Live.CheckedAt.Equal(r.Relay.CheckedAt) || r.Relay.CheckedAt.After(now) {
		return false
	}
	return r.Live.NextCheckAt.After(now) || !r.weeklyDepletedUntil(now).IsZero()
}
