package manager

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"

	"github.com/google/uuid"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

var (
	creditIDPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)
	ErrRefillRoute       = errors.New("could not use the assigned proxy for reset credits, check the proxy and try again")
	ErrRefillUnsupported = errors.New("usage reset credits are unsupported on this route for this provider or platform")
)

type refillProfile struct {
	name, id  string
	relayOnly bool
	active    bool
}

// Refill is read-only unless an exact credit ID and explicit confirmation
// are supplied together. It never chooses a credit or a profile by default.
func (m *Manager) Refill(ctx context.Context, name, creditID string, confirm bool) (RefillResult, error) {
	if !profileName.MatchString(name) {
		return RefillResult{}, errProfileName
	}
	return m.refillTarget(ctx, refillProfile{name: name}, creditID, confirm)
}

func (m *Manager) ListActiveRefillCredits(ctx context.Context) (RefillResult, error) {
	return m.refillTarget(ctx, refillProfile{active: true}, "", false)
}

// ListRefillCreditsByID includes every reported credit, including expired
// and redeemed entries, just like a read-only Refill by profile name.
func (m *Manager) ListRefillCreditsByID(ctx context.Context, id string) (RefillResult, error) {
	if id == "" {
		return RefillResult{}, ErrProfileUnavailable
	}
	return m.refillTarget(ctx, refillProfile{id: id}, "", false)
}

// RefillByID keeps a dashboard preview and its confirmation on the selected
// profile even after a rename. Standbys can refill without becoming active.
// The preview retains the provider's count but offers only usable credits.
func (m *Manager) RefillByID(ctx context.Context, id, creditID string, confirm bool) (RefillResult, error) {
	if id == "" {
		return RefillResult{}, ErrProfileUnavailable
	}
	if _, ok := m.provider.(provider.RefillEligibility); !ok {
		return RefillResult{}, ErrRefillUnsupported
	}
	result, err := m.refillTarget(ctx, refillProfile{id: id}, creditID, confirm)
	if err != nil || confirm {
		return result, err
	}
	result.Credits = m.AvailableRefillCredits(result)
	return result, nil
}

// AvailableRefillCredits filters a preview for interactive selection and
// CLI confirmation hints. Redemption always checks the credit again.
func (m *Manager) AvailableRefillCredits(result RefillResult) []RefillCredit {
	adapter, ok := m.provider.(provider.RefillEligibility)
	if !ok || result.AvailableCount == nil || *result.AvailableCount < 1 {
		return nil
	}
	var available []RefillCredit
	now := time.Now()
	for _, credit := range result.Credits {
		if creditIDPattern.MatchString(credit.ID) && adapter.RefillCreditAvailable(credit, now) {
			available = append(available, credit)
		}
	}
	return available
}

// RelayRefill binds both listing and confirmation to the selected profile ID.
// A profile name may have changed or been reused since the command was shown.
func (m *Manager) RelayRefill(ctx context.Context, id, creditID string, confirm bool) (RefillResult, error) {
	if id == "" || !m.relayActive() {
		return RefillResult{}, ErrProfileUnavailable
	}
	return m.refillTarget(ctx, refillProfile{id: id, relayOnly: true}, creditID, confirm)
}

func (m *Manager) refillTarget(ctx context.Context, target refillProfile, creditID string, confirm bool) (RefillResult, error) {
	if confirm != (creditID != "") || confirm && !creditIDPattern.MatchString(creditID) {
		return RefillResult{}, errors.New("spending a refill requires the exact credit ID and confirmation")
	}
	adapter, ok := m.provider.(provider.RefillAuth)
	if !ok {
		return RefillResult{}, ErrRefillUnsupported
	}
	started := time.Now().UTC()
	refillCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	job, err := m.claimRefill(refillCtx, target)
	if err != nil {
		return RefillResult{}, err
	}
	result, err := m.refill(refillCtx, adapter, job, target, creditID)
	if err == nil && (result.Outcome == "reset" || result.Outcome == "alreadyRedeemed") {
		// Release the lease before the separate, non-switching check. Failure
		// to refresh cannot change the outcome of the completed redemption.
		options := usageOptions{refillRoute: &job.egress}
		if confirm && result.Outcome == "reset" {
			options.resetStarted = started
		}
		if p, checkErr := m.usageByID(ctx, result.ProfileID, options); checkErr == nil &&
			p.Live != nil && p.Live.Health == "ready" && p.Quota != nil {
			result.QuotaRefreshed = true
			result.AvailableCount = p.Quota.ResetCredits
		}
	}
	return result, err
}

// A confirmed reset can supersede only a pre-existing HTTP 429, and only
// when the follow-up check establishes usable ordinary quota. A duplicate
// redemption gives no evidence of when the provider reset the limits.
func (job *usageJob) refillClearsLimit(adapter provider.QuotaSelector, result UsageResult, now time.Time) bool {
	relay := job.record.Relay
	if relay == nil || !relay.CheckedAt.Before(job.resetStarted) {
		return false
	}
	if relay.Health != RelayQuotaExhausted && (relay.HTTPStatus != 429 || relay.Health != "rate_limited") {
		return false
	}
	quota := adapter.SelectionQuota(result)
	if quota.Exhausted || quota.ValidUntil != nil && !quota.ValidUntil.After(now) {
		return false
	}
	return result.Allowed != nil && *result.Allowed || quota.Remaining != nil && *quota.Remaining > 0
}

// Bind the route in the transaction that reserves the profile. Even if
// normal traffic permits direct fallback, a refill must use its assigned
// proxy or stop before requesting credits.
func (m *Manager) claimRefill(ctx context.Context, target refillProfile) (*usageJob, error) {
	var route proxy.Route
	job, err := m.claimUsageForProfile(ctx, target.name, target.id, target.active, func(tx *sql.Tx, r record) error {
		var err error
		route, err = m.proxyRoute(ctx, tx, r.ID)
		if route.DirectFallback || proxyRequestFailed(err) {
			return ErrRefillRoute
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	job.egress = route
	return job, nil
}

func (m *Manager) refill(ctx context.Context, adapter provider.RefillAuth, job *usageJob, target refillProfile, creditID string) (RefillResult, error) {
	defer m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", job.record.ID, job.token)
	if target.relayOnly && (!job.record.Active || !m.relayActive()) {
		return RefillResult{}, ErrProfileUnavailable
	}
	if job.raw == nil || !adapter.SupportsRefillAuth(job.record.AuthMode) || len(job.record.identity) == 0 {
		return RefillResult{}, errors.New("refill requires a verified saved login that supports reset credits")
	}
	// Check the lease and selection under the same writer lock as the cache
	// update. Release it before any provider request. A failed confirmation
	// may still have spent the credit, so invalidate the count beforehand.
	cache := func(count *int) error {
		tx, err := m.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if !jobActive(ctx, tx, job) || m.unchanged(job.record, job.raw) != nil {
			return ErrUsageDiscarded
		}
		if current, err := m.proxyRouteCurrent(ctx, tx, job.egress); err != nil || !current {
			return ErrRefillRoute
		}
		if target.relayOnly {
			active, err := m.active(tx)
			if err != nil || active.ID != target.id || !active.Enabled || !m.relayActive() {
				return ErrUsageDiscarded
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE quota_snapshots
			SET snapshot=json_set(snapshot,'$.reset_credits',?)
			WHERE profile_id=?`, count, job.record.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	var key string
	var authorize func() error
	if creditID != "" {
		// A rename or retry must reuse the same per-profile credit key.
		key = uuid.NewSHA1(uuid.NameSpaceURL, []byte("zss-ai-hub/usage-reset/"+job.record.ID+"/"+creditID)).String()
		authorize = func() error { return cache(nil) }
	}
	var result RefillResult
	var err error
	if job.egress.Proxy != nil {
		routed, ok := adapter.(provider.RoutedRefill)
		if !ok {
			return RefillResult{}, ErrRefillUnsupported
		}
		result, err = routed.UsageResetCreditsRouted(ctx, job.raw, creditID, key, authorize, profileTransport{m, job.egress})
		if proxyRequestFailed(err) && !errors.Is(err, ErrRefillUnknown) {
			return RefillResult{}, ErrRefillRoute
		}
	} else {
		native, ok := adapter.(provider.Refill)
		if !ok {
			return RefillResult{}, ErrRefillUnsupported
		}
		result, err = native.UsageResetCredits(ctx, job.raw, creditID, key, authorize)
	}
	if err != nil {
		return RefillResult{}, err
	}
	if err := cache(result.AvailableCount); err != nil && result.Outcome == "" {
		return RefillResult{}, err
	}
	result.Name, result.ProfileID = job.record.Name, job.record.ID
	return result, nil
}
