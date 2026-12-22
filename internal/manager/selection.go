package manager

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrCandidateChanged = errors.New("the next profile changed, review the current selection and retry")

func (m *Manager) SwitchNext(ctx context.Context) (Profile, error) {
	return m.SwitchStandby(ctx, "", SwitchOptions{})
}

// SwitchExpected runs the normal standby selection under the activation
// transaction, but only switches if the displayed candidate still wins.
func (m *Manager) SwitchExpected(ctx context.Context, expectedID string) (Profile, error) {
	if expectedID == "" {
		return Profile{}, ErrCandidateChanged
	}
	return m.SwitchStandby(ctx, expectedID, SwitchOptions{})
}

// SwitchStandby optionally requires the displayed candidate to still win.
func (m *Manager) SwitchStandby(ctx context.Context, expectedID string, options SwitchOptions) (Profile, error) {
	return m.SwitchStandbyForFamily(ctx, quotaFamilies(m.provider).Primary, expectedID, options)
}

// SwitchStandbyForFamily explicitly selects a replacement using the requested
// quota family, regardless of the automatic switch mode.
func (m *Manager) SwitchStandbyForFamily(ctx context.Context, family, expectedID string, options SwitchOptions) (Profile, error) {
	var route *familyRoute
	if family != quotaFamilies(m.provider).Primary {
		adapter, err := m.familyAdapter(family)
		if err != nil {
			return Profile{}, err
		}
		route = &familyRoute{adapter: adapter, family: family}
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback()
	policy, err := m.readPolicy(tx)
	if err != nil {
		return Profile{}, err
	}
	current, err := m.active(tx)
	if err != nil && !errors.Is(err, errNoActive) {
		return Profile{}, err
	}
	opts := activationOptions{requireReady: true, restartDaemon: options.RestartDaemon}
	reason := "next"
	var next record
	requireProxy, err := m.standbyNeedsProxy(ctx, tx, current.ID, policy)
	if err != nil {
		return Profile{}, err
	}
	if route == nil {
		next, err = m.chooseStandby(ctx, tx, current.Name, policy, expectedID, requireProxy)
	} else {
		if m.relayRunning != nil {
			route.relay, err = m.relayRunning(m.root)
			if err != nil {
				return Profile{}, errors.New("cannot verify relay status for family selection")
			}
		}
		route.policy = policy
		opts.route, opts.relayOnly, opts.explicitNext = route, route.relay, true
		reason += "_" + family
		next, err = m.chooseFamilyStandby(ctx, tx, current.Name, expectedID, *route, requireProxy)
	}
	if err != nil {
		return Profile{}, err
	}
	if next.ID == "" {
		if expectedID != "" {
			// Keep any invalidated file observation for the next dashboard read.
			return Profile{}, errors.Join(ErrCandidateChanged, tx.Commit())
		}
		return Profile{}, errors.Join(errors.New("no eligible standby with fresh quota, run zai usage "+m.provider.ID()), tx.Commit())
	}
	if err := m.activate(ctx, tx, &next, reason, opts); err != nil {
		return Profile{}, err
	}
	next.Active = true
	return next.display(), nil
}

func (m *Manager) switchReason(r record, policy SwitchPolicy, now time.Time, relay bool) string {
	// A confirmed rejection can outlive the request that received it.
	// A later check can supply a ready standby for the next user turn.
	if relay && !policy.QuotaPaused && r.relayQuotaBlocked(now) &&
		r.Enabled && !r.cooling(now) && r.relayLoginValid(m.provider, now) {
		return "quota"
	}
	// A failed observation is retained until the next check succeeds. Its
	// deadline still limits how long that failure can authorize a switch,
	// including when a different profile has just been refreshed. A
	// confirmed weekly depletion remains valid through its own reset.
	if r.Live != nil && (r.Live.CheckedAt.After(now) ||
		!r.Live.NextCheckAt.After(now) && !r.hasCurrentWeeklyDepletion(now)) {
		return ""
	}
	switch r.health(now) {
	case "depleted":
		if !policy.QuotaPaused {
			return "quota"
		}
	case "ready":
		if policy.QuotaPaused {
			return ""
		}
		if policy.Pools != "" {
			if policy.pools(r.Quota, now).blocked {
				return "pool_quota"
			}
		} else if r.lowBalance(policy) {
			return "quota"
		}
	case "auth_required", "refresh_failed":
		if policy.InvalidAuth {
			return "auth_required"
		}
	case "local_error":
		// Do not replace an invalid, unrecognized or unreadable file.
		if policy.InvalidAuth && r.Status == "missing" {
			return "auth_required"
		}
	case "unavailable", "network_error", "rate_limited", "forbidden", "invalid_response", "route_error", "error":
		if r.Relay != nil && r.Relay.Health == "ok" && r.Relay.CheckedAt.After(r.Live.CheckedAt) {
			return ""
		}
		if policy.FailureThreshold > 0 && r.Live != nil && r.Live.ConsecutiveFailures >= policy.FailureThreshold {
			return "refresh_failures"
		}
	}
	return ""
}

func (r record) lowBalance(policy SwitchPolicy) bool {
	value := r.Quota.Selection.Remaining
	return value != nil && *value <= policy.Threshold
}

func (m *Manager) chooseStandby(ctx context.Context, tx *sql.Tx, current string, policy SwitchPolicy, expectedID string, requireProxy bool) (record, error) {
	candidates, err := m.records(tx, false)
	if err != nil {
		return record{}, err
	}
	return m.chooseStandbyFrom(ctx, tx, candidates, current, policy, expectedID, requireProxy)
}

func (m *Manager) chooseStandbyFrom(ctx context.Context, tx *sql.Tx, candidates []record, current string, policy SwitchPolicy, expectedID string, requireProxy bool) (record, error) {
	return m.chooseVerifiedStandby(ctx, tx, candidates, current, policy.Strategy, expectedID, requireProxy, func(r record, now time.Time) (SelectionQuota, bool) {
		if !r.eligibleForSelection(policy, now) {
			return SelectionQuota{}, false
		}
		return r.Quota.Selection, true
	})
}

func (m *Manager) chooseFamilyStandby(ctx context.Context, tx *sql.Tx, current, expectedID string, route familyRoute, requireProxy bool) (record, error) {
	candidates, err := m.records(tx, false)
	if err != nil {
		return record{}, err
	}
	return m.chooseVerifiedStandby(ctx, tx, candidates, current, route.policy.Strategy, expectedID, requireProxy, route.eligible)
}

func (m *Manager) chooseVerifiedStandby(ctx context.Context, tx *sql.Tx, candidates []record, current, strategy, expectedID string,
	requireProxy bool, quota func(record, time.Time) (SelectionQuota, bool)) (record, error) {
	relay := m.relayActive()
	for {
		now := time.Now()
		best := rankStandby(candidates, current, strategy, func(r record) (SelectionQuota, bool) {
			if r.Active || r.Name == current {
				return SelectionQuota{}, false
			}
			return quota(r, now)
		})
		if best < 0 {
			return record{}, nil
		}
		r := candidates[best]
		usable, err := m.proxyStandbyEligible(ctx, tx, r.ID, relay, requireProxy)
		if err != nil {
			return record{}, err
		}
		if !usable {
			candidates[best].Enabled = false
			continue
		}
		if expectedID != "" && r.ID != expectedID {
			return record{}, nil
		}
		// Recheck the selected file before publishing. A changed file
		// invalidates its old quota, even for a legitimate rotation.
		m.observe(&r)
		if err := r.saveObservation(tx); err != nil {
			return record{}, err
		}
		if _, eligible := quota(r, time.Now()); !eligible {
			candidates[best].Enabled = false // skip for this decision only
			continue
		}
		return r, nil
	}
}

func (r record) eligibleStandby(current string, policy SwitchPolicy, now time.Time) bool {
	return !r.Active && r.Name != current && r.eligibleForSelection(policy, now)
}

func (r record) eligibleForSelection(policy SwitchPolicy, now time.Time) bool {
	if !r.Enabled || r.busy(now) || r.health(now) != "ready" || r.familyHeld(r.PrimaryFamily(), now) {
		return false
	}
	if !policy.QuotaPaused && policy.Pools != "" {
		return policy.pools(r.Quota, now).usable
	}
	return !r.lowBalance(policy)
}

// Profiles are in name order. Flat follows that list. Smart uses measured
// weekly balances first and never turns an unknown weekly value into 100%.
func bestStandby(records []record, current string, policy SwitchPolicy, now time.Time) int {
	return rankStandby(records, current, policy.Strategy, func(r record) (SelectionQuota, bool) {
		if !r.eligibleStandby(current, policy, now) {
			return SelectionQuota{}, false
		}
		return r.Quota.Selection, true
	})
}

func rankStandby(records []record, current, strategy string, quota func(record) (SelectionQuota, bool)) int {
	// Flat is the default predictable policy. Walk the profile list from the
	// current entry and wrap at the end. Keep round-robin as a compatibility
	// spelling for older saved policies.
	if strategy == "flat" || strategy == "round-robin" {
		for i, r := range records {
			_, eligible := quota(r)
			if !eligible || r.Name <= current {
				continue
			}
			return i
		}
		for i, r := range records {
			_, eligible := quota(r)
			if !eligible {
				continue
			}
			return i
		}
		return -1
	}

	candidates := make([]standbyCandidate, 0, len(records))
	weeklyKnown := false
	for i, r := range records {
		q, eligible := quota(r)
		if !eligible {
			continue
		}
		weekly, weeklyReset := q.WeeklyRemaining, q.WeeklyResetAt
		if weekly == nil {
			weekly, weeklyReset = weeklySelectionBalance(r)
		}
		weeklyKnown = weeklyKnown || weekly != nil
		candidates = append(candidates, standbyCandidate{i, q, weekly, weeklyReset})
	}
	if len(candidates) == 0 {
		return -1
	}
	if weeklyKnown {
		best := -1
		for i, c := range candidates {
			if c.weekly == nil {
				continue
			}
			if best < 0 || smartWeeklyBetter(c, candidates[best]) {
				best = i
			}
		}
		if best >= 0 {
			return candidates[best].index
		}
	}
	return rankSmartShort(candidates)
}

type standbyCandidate struct {
	index       int
	quota       SelectionQuota
	weekly      *float64
	weeklyReset *time.Time
}

func smartWeeklyBetter(candidate, current standbyCandidate) bool {
	if current.weekly == nil || *candidate.weekly > *current.weekly {
		return true
	}
	if *candidate.weekly < *current.weekly {
		return false
	}
	if candidate.quota.Remaining != nil && (current.quota.Remaining == nil || *candidate.quota.Remaining > *current.quota.Remaining) {
		return true
	}
	if candidate.quota.Remaining == nil || current.quota.Remaining == nil || *candidate.quota.Remaining != *current.quota.Remaining {
		return false
	}
	if candidate.weeklyReset != nil || current.weeklyReset != nil {
		if candidate.weeklyReset == nil {
			return false
		}
		if current.weeklyReset == nil || candidate.weeklyReset.Before(*current.weeklyReset) {
			return true
		}
		if !candidate.weeklyReset.Equal(*current.weeklyReset) {
			return false
		}
	}
	return candidate.index < current.index
}

func rankSmartShort(candidates []standbyCandidate) int {
	best := -1
	for i, c := range candidates {
		if c.quota.Remaining != nil && (best < 0 || candidates[best].quota.Remaining == nil || *c.quota.Remaining > *candidates[best].quota.Remaining) {
			best = i
		}
	}
	if best < 0 {
		return candidates[0].index
	}
	cutoff := *candidates[best].quota.Remaining - 10
	for i, c := range candidates {
		if c.quota.Remaining == nil || *c.quota.Remaining < cutoff || c.quota.ResetAt == nil {
			continue
		}
		b := candidates[best]
		if b.quota.ResetAt == nil || c.quota.ResetAt.Before(*b.quota.ResetAt) ||
			(c.quota.ResetAt.Equal(*b.quota.ResetAt) && (*c.quota.Remaining > *b.quota.Remaining ||
				(*c.quota.Remaining == *b.quota.Remaining && i < best))) {
			best = i
		}
	}
	return candidates[best].index
}

func weeklySelectionBalance(r record) (*float64, *time.Time) {
	if r.Quota == nil {
		return nil, nil
	}
	if r.Quota.Selection.WeeklyRemaining != nil {
		return r.Quota.Selection.WeeklyRemaining, r.Quota.Selection.WeeklyResetAt
	}
	var balance *float64
	var reset *time.Time
	for _, window := range r.Quota.Windows {
		if window.Pool != r.PrimaryFamily() || window.Window != "weekly" || window.RemainingPercent == nil {
			continue
		}
		if balance == nil || *window.RemainingPercent < *balance {
			value := *window.RemainingPercent
			balance = &value
		}
		if window.ResetAt != nil && (reset == nil || window.ResetAt.Before(*reset)) {
			value := *window.ResetAt
			reset = &value
		}
	}
	return balance, reset
}
