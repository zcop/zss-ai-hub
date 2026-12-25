package ui

import (
	"fmt"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
)

// RotationRole is ordered the way the dashboards group profiles.
type RotationRole int

const (
	RoleActive RotationRole = iota
	RoleStandby
	RoleOut
	RoleDisabled
)

func (r RotationRole) String() string {
	return [...]string{"Active", "Standby", "Out", "Disabled"}[r]
}

// DashboardRole combines current activation and enabled state with the
// manager's standby decision. A profile's health alone cannot establish it.
func DashboardRole(p manager.Profile, eligible bool) RotationRole {
	switch {
	case p.Active:
		return RoleActive
	case !p.Enabled:
		return RoleDisabled
	case eligible:
		return RoleStandby
	default:
		return RoleOut
	}
}

// A failed attempt updates Live independently of the last successful quota.
// Keep historical balances in details, away from the live table and sort keys.
func CachedQuota(p manager.Profile) bool {
	if p.Quota == nil {
		return false
	}
	if p.Live == nil || p.Status != "saved" || p.Health == "stale" || p.Health == "refresh_needed" {
		return true
	}
	return p.Live.CheckedAt.After(p.Quota.ObservedAt) || p.Live.HTTPStatus >= 300 ||
		p.Live.Health != "" && p.Live.Health != "ready"
}

// AGYFailureLabel describes a native worker outcome without inferring an
// HTTP status. Callers display any observed status separately.
func AGYFailureLabel(p manager.Profile) string {
	if p.Provider != "antigravity" || !p.Enabled || p.Status != "saved" {
		return ""
	}
	switch p.Health {
	case "verification_required":
		return "Google verification required"
	case "auth_required":
		return "re-login required"
	case "local_error":
		return "AGY CLI unavailable"
	case "network_error":
		return "network error"
	case "rate_limited":
		return "rate limited"
	case "unavailable":
		return "service unavailable"
	case "forbidden":
		return "access denied"
	case "model_error":
		return "model error"
	case "request_error":
		return "request rejected"
	case "timeout":
		return "request timed out"
	case "capacity":
		return "model at capacity"
	}
	return ""
}

// HealthLabel is the full dashboard label, independent of terminal width.
func HealthLabel(p manager.Profile, now time.Time) string {
	if !p.Enabled {
		return "disabled"
	}
	if p.Status != "saved" {
		switch p.Status {
		case "missing", "changed", "invalid", "unreadable", "storage_error":
			return strings.ReplaceAll(p.Status, "_", " ")
		}
		return "file error"
	}
	// Keep the provider's required action visible ahead of HTTP status
	// and cached quota. Google verification is distinct from re-login.
	if label := AGYFailureLabel(p); label != "" {
		return label
	}
	if p.Health == "auth_required" || p.Health == "refresh_failed" {
		return "re-login required"
	}
	switch p.CurrentLimit(now) {
	case manager.LimitShort:
		return "cooldown"
	case manager.LimitWeekly:
		return "depleted"
	case manager.LimitThrottled:
		return "rate limited"
	case manager.LimitOverloaded:
		return "overloaded"
	}
	if p.Live != nil && p.Live.HTTPStatus >= 300 && p.Live.HTTPStatus <= 599 {
		return fmt.Sprintf("HTTP %d", p.Live.HTTPStatus)
	}
	switch p.Health {
	case "ready", "stale", "depleted", "cooldown":
		return QuotaLabel(p, now)
	case "pending", "unsupported", "unavailable", "forbidden":
		return p.Health
	case "refresh_needed":
		return "refresh needed"
	case "credentials_rotated":
		return "login changed"
	case "rate_limited":
		return "rate limited"
	case "network_error":
		return "network error"
	case "route_error":
		return "route error"
	case "proxy_error":
		return "proxy error"
	case "invalid_response":
		return "invalid response"
	default:
		return "check failed"
	}
}
