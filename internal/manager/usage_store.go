package manager

import (
	"database/sql"
	"encoding/json"
	"time"

	"zss.local/zai/internal/manager/provider"
)

func saveUsage(tx *sql.Tx, adapter provider.QuotaSelector, r *record, result UsageResult, now time.Time) error {
	next := now.Add(DefaultRefreshInterval)
	switch result.Health {
	case "ready":
		next = now.Add(r.RefreshInterval())
		selection := adapter.SelectionQuota(result)
		if selection.ValidUntil != nil && selection.ValidUntil.Before(next) {
			next = *selection.ValidUntil
			if !next.After(now) {
				result.Health = "stale"
				next = now.Add(time.Minute)
			}
		}
		if _, ok := adapter.(provider.HomeUsage); ok {
			for _, w := range result.Windows {
				if w.ResetAt != nil && w.ResetAt.After(now) && w.ResetAt.Before(next) {
					next = *w.ResetAt
				}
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
	case "unsupported", "auth_required":
		// Expired and API-key profiles can be repaired outside ZAI.
	case "network_error", "unavailable", "rate_limited", "credentials_rotated", "proxy_error":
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
	case "proxy_error":
		if r.Live != nil {
			live.ConsecutiveFailures = r.Live.ConsecutiveFailures
		}
	default:
		live.ConsecutiveFailures = 1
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
	_, err = tx.Exec(`INSERT INTO quota_snapshots(profile_id,snapshot) VALUES(?,?)
			ON CONFLICT(profile_id) DO UPDATE SET snapshot=excluded.snapshot`, r.ID, string(data))
	return err
}
