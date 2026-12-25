package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// Active identifies the actual selection after this decision. Candidate
// identifies the profile that can serve SelectedFamily. The caller must
// explicitly request that family from its client.
type RouteResult struct {
	PreferredFamily string `json:"preferred_family"`
	SelectedFamily  string `json:"selected_family,omitempty"`
	Fallback        string `json:"fallback"`
	Active          string `json:"active,omitempty"`
	ActiveID        string `json:"active_id,omitempty"`
	Candidate       string `json:"candidate,omitempty"`
	CandidateID     string `json:"candidate_id,omitempty"`
	Outcome         string `json:"outcome"`
	BlockedReason   string `json:"blocked_reason,omitempty"`
	Switched        bool   `json:"switched"`
	RestartFailed   bool   `json:"restart_failed,omitempty"`
}

type familyRoute struct {
	adapter provider.QuotaFamilies
	policy  SwitchPolicy
	family  string
	relay   bool
}

var errFamilyFallback = errors.New("choose same-family-first, same-account-first or strict-family")

func ValidFamilyFallback(strategy string) bool {
	switch strategy {
	case "same-family-first", "same-account-first", "strict-family":
		return true
	}
	return false
}

// Route selection uses the requested family's allowance instead of the
// ordinary balance. Authentication errors and older cached readings still
// disqualify the entire login. An alternate-family response can lack
// ordinary usage support, in which case the relay route was never verified.
func (route familyRoute) eligible(r record, now time.Time) (SelectionQuota, bool) {
	families := route.adapter.Families()
	if !r.Enabled || r.Status != "saved" || !route.adapter.SupportsFamilyAuth(r.AuthMode) || r.busy(now) || r.cooling(now) ||
		r.familyHeld(route.family, now) || r.ExpiresAt != nil && !r.ExpiresAt.After(now) ||
		route.relay && !r.relayLoginValid(route.adapter, now) {
		return SelectionQuota{}, false
	}
	live, q := r.Live, r.Quota
	if !r.freshQuota(now) {
		return SelectionQuota{}, false
	}
	if live.Health != "ready" && !(live.Health == "unsupported" && live.HTTPStatus == 200 &&
		route.family != families.Primary && !route.relay) {
		return SelectionQuota{}, false
	}
	quota, known := route.adapter.FamilyQuota(q, route.family)
	if !known || quota.Exhausted || quota.ValidUntil != nil && !quota.ValidUntil.After(now) {
		return SelectionQuota{}, false
	}
	threshold := route.policy.Threshold
	if route.family == families.Alternate {
		threshold = route.policy.AlternateThreshold
	}
	if r.poolFamilies != nil && !route.policy.QuotaPaused && route.policy.includesPool(route.family) {
		threshold = route.policy.PoolThreshold
	}
	// A replacement must still qualify as the active route on the next
	// call, even when a different named pool has ample capacity.
	if quota.Remaining != nil && *quota.Remaining <= threshold {
		return quota, false
	}
	if !r.Active && !route.policy.QuotaPaused && route.policy.Pools != "" {
		return quota, r.evaluatePools(route.policy, now).usable
	}
	return quota, true
}

func (route familyRoute) choose(records []record, current record, fallback string, now time.Time) (record, string) {
	if _, ok := route.eligible(current, now); ok {
		return current, route.family
	}
	families := route.adapter.Families()
	alternate := route
	alternate.family = families.Alternate
	if alternate.family == route.family {
		alternate.family = families.Primary
	}
	if fallback == "same-account-first" {
		if _, ok := alternate.eligible(current, now); ok {
			return current, alternate.family
		}
	}
	if i := route.bestStandby(records, current.Name, now); i >= 0 {
		return records[i], route.family
	}
	if fallback != "strict-family" {
		if _, ok := alternate.eligible(current, now); ok {
			return current, alternate.family
		}
		if i := alternate.bestStandby(records, current.Name, now); i >= 0 {
			return records[i], alternate.family
		}
	}
	return record{}, ""
}

func (route familyRoute) bestStandby(records []record, current string, now time.Time) int {
	return rankStandby(records, current, route.policy.Strategy, func(r record) (SelectionQuota, bool) {
		if r.Active {
			return SelectionQuota{}, false
		}
		return route.eligible(r, now)
	})
}

// ResolveRoute only reads cached observations until an explicit application.
// It neither issues model requests nor changes a client's requested family.
func (m *Manager) ResolveRoute(ctx context.Context, family, fallback string, apply bool) (RouteResult, error) {
	return m.ResolveRouteWithOptions(ctx, family, fallback, apply, SwitchOptions{})
}

func (m *Manager) ResolveRouteWithOptions(ctx context.Context, family, fallback string, apply bool, options SwitchOptions) (RouteResult, error) {
	result := RouteResult{PreferredFamily: family, Fallback: fallback}
	if fallback != "" && !ValidFamilyFallback(fallback) {
		return result, errFamilyFallback
	}
	adapter, err := m.familyAdapter(family)
	if err != nil {
		return result, err
	}
	if m.db == nil {
		if apply {
			return result, errors.New("a writable catalog is required")
		}
		if fallback == "" {
			result.Fallback = DefaultSwitchPolicy().FamilyFallback
		}
		result.Outcome = "no_route"
		return result, ctx.Err()
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !apply})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return result, err
	}
	if version < 9 {
		return result, errors.New("family routing requires catalog migration, run zai accounts first")
	}
	policy, err := m.readPolicy(tx)
	if err != nil {
		return result, err
	}
	if fallback == "" {
		result.Fallback = policy.FamilyFallback
	}
	records, err := m.records(tx, false)
	if err != nil {
		return result, err
	}
	if len(records) == 0 {
		result.Outcome = "no_route"
		return result, nil
	}
	var current record
	for _, r := range records {
		if r.Active {
			current = r
			break
		}
	}
	result.Active, result.ActiveID = current.Name, current.ID
	route := familyRoute{adapter: adapter, policy: policy, family: family}
	if m.relayRunning != nil {
		route.relay, err = m.relayRunning(m.root)
		if err != nil {
			return result, errors.New("cannot verify relay status for family routing")
		}
	}
	target, selected, err := m.chooseFamilyRoute(ctx, tx, route, records, current, result.Fallback, version)
	if err != nil {
		return result, err
	}
	if target.ID == "" {
		result.Outcome = "no_route"
		return result, nil
	}
	route.family = selected
	result.Candidate, result.CandidateID, result.SelectedFamily = target.Name, target.ID, selected
	if !target.Active {
		result.Outcome = "switch_required"
		switch {
		case policy.Mode != "auto":
			result.BlockedReason = "manual_mode"
		case policy.QuotaPaused:
			result.BlockedReason = "quota_paused"
		case !m.hasActivation(current, route.relay):
			result.BlockedReason = "activation_required"
		case current.busy(time.Now()):
			result.BlockedReason = "check_running"
		}
		if !apply || result.BlockedReason != "" {
			return result, nil
		}
	}
	// The active grant may have rotated since the last reading. Do not
	// switch on stale evidence about either participant.
	if apply {
		result.Outcome = "switch_blocked"
		if !target.Active {
			if _, err := m.validatedSnapshot(current); err != nil {
				return result, err
			}
		}
		if err := m.observe(&target); err != nil {
			return result, err
		}
		if _, ok := route.eligible(target, time.Now()); !ok {
			return result, ErrCandidateChanged
		}
	}
	if target.Active {
		if w, worker := m.provider.(provider.Worker); worker && apply && selected != target.PrimaryFamily() {
			err := m.withVerifiedWorker(ctx, tx, w, target, func() error {
				if _, ok := route.eligible(target, time.Now()); !ok {
					return ErrCandidateChanged
				}
				if err := m.selectWorkerFamily(tx, &target, selected); err != nil {
					return err
				}
				return tx.Commit()
			})
			if err != nil {
				if errors.Is(err, provider.ErrWorkerBusy) {
					result.BlockedReason = "worker_busy"
				}
				return result, err
			}
		}
		result.Outcome = "active_ready"
		if selected != family {
			result.Outcome = "family_fallback"
		}
		return result, nil
	}
	opts := activationOptions{requireReady: true, relayOnly: route.relay, route: &route, restartDaemon: options.RestartDaemon}
	err = m.activate(ctx, tx, &target, "route_"+selected, opts)
	if err != nil && !errors.Is(err, ErrSwitchRestartFailed) {
		switch {
		case errors.Is(err, provider.ErrWorkerBusy):
			result.BlockedReason = "worker_busy"
		case errors.Is(err, ErrDaemonBusy):
			result.BlockedReason = "daemon_busy"
		case errors.Is(err, ErrDaemonMustStop):
			result.BlockedReason = "daemon_must_stop"
		}
		return result, err
	}
	result.Active, result.ActiveID = target.Name, target.ID
	result.Switched, result.RestartFailed = true, err != nil
	result.Outcome = "account_switch"
	if selected != family {
		result.Outcome = "account_and_family_fallback"
	}
	return result, err
}

// Apply the same proxy requirement to both families. Changing families
// cannot make a blocked active route usable. Older read-only catalogs had
// only direct routing, and have no proxy tables to query.
func (m *Manager) chooseFamilyRoute(ctx context.Context, tx *sql.Tx, route familyRoute, records []record, current record, fallback string, version int) (record, string, error) {
	if version >= 13 {
		required, err := m.standbyNeedsProxy(ctx, tx, current.ID, route.policy)
		if err != nil {
			return record{}, "", err
		}
		for i, r := range records {
			if !r.Enabled {
				continue
			}
			usable, err := m.proxyStandbyEligible(ctx, tx, r.ID, route.relay, required)
			if err != nil {
				return record{}, "", err
			}
			if !usable {
				records[i].Enabled = false
				if r.Active {
					current.Enabled = false
				}
			}
		}
	}
	target, family := route.choose(records, current, fallback, time.Now())
	return target, family, nil
}
