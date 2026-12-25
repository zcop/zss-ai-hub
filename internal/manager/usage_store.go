package manager

import (
	"database/sql"
	"encoding/json"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// A failed connection cannot clear a login rejection, a provider hold or
// a known empty window. Do not give an expired service failure a new lease.
func (r record) keepHealthOnDisconnect(now time.Time) bool {
	live := r.Live
	if live == nil || live.CheckedAt.After(now) {
		return false
	}
	if r.workerAccessDenied() || r.authRejected() || live.RetryAt != nil && live.RetryAt.After(now) ||
		r.relayQuotaBlocked(now) || r.hasCurrentWeeklyDepletion(now) {
		return true
	}
	if live.Health == "rate_limited" {
		return live.NextCheckAt.After(now) || live.LimitResetAt != nil && live.LimitResetAt.After(now)
	}
	return r.relayWaiting(now) && live.Health != "network_error" ||
		live.Health == "ready" && r.freshQuota(now) && r.Quota.Selection.Exhausted
}

// Keep the original observation time and limit evidence. If the check was
// already due, back off without extending the freshness of an old balance.
func (r record) deferDisconnectedCheck(tx *sql.Tx, now time.Time) error {
	if r.scheduledCheckAt(now).After(now) {
		return nil
	}
	live := r.Live
	if live.Health == "ready" {
		live.Health = "stale"
	}
	next := now.Add(time.Minute)
	if reset := live.LimitResetAt; reset != nil && reset.After(now) && reset.Before(next) {
		next = *reset
	}
	if live.RetryAt != nil && live.RetryAt.After(next) {
		next = *live.RetryAt
	}
	live.NextCheckAt = next
	_, err := tx.Exec("UPDATE live_checks SET health=?, next_check_at=? WHERE profile_id=?", live.Health, next, r.ID)
	return err
}

func saveUsage(tx *sql.Tx, adapter provider.QuotaSelector, r *record, result UsageResult, now time.Time) error {
	next := now.Add(DefaultRefreshInterval)
	switch result.Health {
	case "ready":
		next = now.Add(r.RefreshInterval())
		if _, ok := adapter.(provider.HomeUsage); ok {
			// Worker families expire independently. An elapsed Gemini reset
			// must not mark a fresh reading of another family stale.
			for _, w := range result.Windows {
				if w.ResetAt == nil {
					continue
				}
				reset := *w.ResetAt
				if !reset.After(now) {
					reset = now.Add(time.Minute)
				}
				if reset.Before(next) {
					next = reset
				}
			}
		} else if selection := adapter.SelectionQuota(result); selection.ValidUntil != nil && selection.ValidUntil.Before(next) {
			next = *selection.ValidUntil
			if !next.After(now) {
				result.Health = "stale"
				next = now.Add(time.Minute)
			}
		}
		if r.ExpiresAt != nil && r.ExpiresAt.After(now) && r.ExpiresAt.Before(next) {
			next = *r.ExpiresAt
		}
		if result.Health == "ready" {
			policy, err := providerPolicy(tx, r.Provider)
			if err != nil {
				return err
			}
			next = policy.poolDeadline(next, now, result.Windows)
		}
	case "unsupported", "auth_required", "verification_required":
		// Expired and API-key profiles can be repaired outside ZAI.
	case "network_error", "timeout", "unavailable", "rate_limited", "credentials_rotated", "proxy_error":
		next = now.Add(time.Minute)
	default:
		next = now.Add(5 * time.Minute)
	}
	return storeUsage(tx, adapter, r, result, now, next)
}

func storeUsage(tx *sql.Tx, adapter provider.QuotaSelector, r *record, result UsageResult, now, next time.Time) error {
	if result.RetryAt != nil && result.RetryAt.After(next) {
		next = *result.RetryAt
	}
	live := &LiveCheck{Health: result.Health, HTTPStatus: result.HTTPStatus, CheckedAt: now, NextCheckAt: next, RetryAt: result.RetryAt}
	switch result.Health {
	case "ready", "stale", "unsupported", "credentials_rotated":
		// None of these is evidence of a broken profile or service.
	case "proxy_error", "network_error", "timeout", "capacity", "model_error", "request_error":
		// An interrupted check supplies no new evidence about the account.
		if r.Live != nil {
			live.ConsecutiveFailures = r.Live.ConsecutiveFailures
		}
	default:
		live.ConsecutiveFailures = 1
		if result.Health == "local_error" && r.poolFamilies != nil && r.Status == "saved" {
			// A CLI launch problem says nothing about the login.
			live.ConsecutiveFailures = 0
		}
		if r.Live != nil {
			live.ConsecutiveFailures += r.Live.ConsecutiveFailures
		}
	}
	if err := r.saveLimit(tx, live, result); err != nil {
		return err
	}
	r.Live = live
	_, err := tx.Exec(`INSERT INTO live_checks(profile_id,health,http_status,checked_at,next_check_at,retry_at,consecutive_failures)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(profile_id) DO UPDATE SET health=excluded.health,
		http_status=excluded.http_status, checked_at=excluded.checked_at,
		next_check_at=excluded.next_check_at, retry_at=excluded.retry_at,
		consecutive_failures=excluded.consecutive_failures`, r.ID, result.Health, result.HTTPStatus, now, next, result.RetryAt, live.ConsecutiveFailures)
	if err != nil {
		return err
	}
	if result.Health == "ready" || result.Health == "stale" || (result.Health == "unsupported" && result.HTTPStatus == 200) {
		return saveQuota(tx, adapter, r, result, now)
	}
	return nil
}

func saveQuota(tx *sql.Tx, adapter provider.QuotaSelector, r *record, result UsageResult, now time.Time) error {
	r.Quota = &Quota{ObservedAt: now, Plan: result.Plan, ResetCredits: result.ResetCredits,
		Allowed: result.Allowed, FamilyAllowed: result.FamilyAllowed,
		Windows: result.Windows, Selection: adapter.SelectionQuota(result)}
	data, err := json.Marshal(r.Quota)
	if err != nil {
		return err
	}
	if r.workerAlternate {
		// Persist the adapter's default projection for older readers.
		// Return the same selected balances as subsequent catalog reads.
		if families, ok := adapter.(provider.QuotaFamilies); ok {
			r.Quota.Selection, _ = families.FamilyQuota(r.Quota, r.PrimaryFamily())
		}
	}
	_, err = tx.Exec(`INSERT INTO quota_snapshots(profile_id,snapshot) VALUES(?,?)
			ON CONFLICT(profile_id) DO UPDATE SET snapshot=excluded.snapshot`, r.ID, string(data))
	return err
}
