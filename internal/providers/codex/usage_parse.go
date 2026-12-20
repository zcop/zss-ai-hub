package codex

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"zss.local/zai/internal/manager/provider"
)

type whamWindow struct {
	Seconds int64           `json:"limit_window_seconds"`
	Used    *float64        `json:"used_percent"`
	Reset   json.RawMessage `json:"reset_at"`
	After   *int64          `json:"reset_after_seconds"`
}

type whamLimit struct {
	Allowed   *bool       `json:"allowed"`
	Reached   bool        `json:"limit_reached"`
	Primary   *whamWindow `json:"primary_window"`
	Secondary *whamWindow `json:"secondary_window"`
}

type whamPool struct {
	whamLimit
	ID   string     `json:"limit_id"`
	Name string     `json:"limit_name"`
	Rate *whamLimit `json:"rate_limit"`
}

var quotaIdentifier = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Keep freeform provider messages and any reflected credential values out
// of the catalog. Only short plan and pool identifiers may leave this parser.
func usageIdentifier(value string, secrets []string) string {
	value = strings.TrimSpace(value)
	for _, secret := range secrets {
		if secret != "" && strings.Contains(value, secret) {
			return ""
		}
	}
	value = strings.ToLower(strings.ReplaceAll(value, " ", "_"))
	if !quotaIdentifier.MatchString(value) {
		return ""
	}
	return value
}

func parseUsage(body []byte, now time.Time, secrets ...string) provider.UsageResult {
	var data struct {
		Plan         string          `json:"plan_type"`
		Codex        *whamLimit      `json:"rate_limit"`
		Review       *whamLimit      `json:"code_review_rate_limit"`
		Additional   json.RawMessage `json:"additional_rate_limits"`
		ResetCredits json.RawMessage `json:"rate_limit_reset_credits"`
		Error        json.RawMessage `json:"error"`
	}
	if !utf8.Valid(body) || json.Unmarshal(body, &data) != nil || (data.Error != nil && string(data.Error) != "null") {
		return provider.UsageResult{Health: "invalid_response"}
	}
	result := provider.UsageResult{Plan: usageIdentifier(data.Plan, secrets)}
	var credits struct {
		Available *int `json:"available_count"`
	}
	if json.Unmarshal(data.ResetCredits, &credits) == nil && credits.Available != nil && *credits.Available >= 0 {
		result.ResetCredits = credits.Available
	}
	if data.Codex != nil {
		result.Allowed = data.Codex.Allowed
		if data.Codex.Reached {
			allowed := false
			result.Allowed = &allowed
		}
		data.Codex.addWindows(&result, "codex", now)
	}
	if data.Review != nil {
		recordReviewAllowance(&result, data.Review.Allowed, data.Review.Reached)
		data.Review.addWindows(&result, "review", now)
	}
	for _, pool := range extraPools(data.Additional) {
		id := usageIdentifier(pool.ID, secrets)
		if id == "" {
			id = usageIdentifier(pool.Name, secrets)
			if canonicalPool(id) == "review" {
				continue // Only an explicit limit ID identifies this family.
			}
		}
		if id == "" || id == "codex" {
			continue
		}
		limit := pool.whamLimit
		if pool.Rate != nil {
			limit = *pool.Rate
		}
		if canonicalPool(id) == "review" {
			recordReviewAllowance(&result, limit.Allowed, limit.Reached)
		}
		limit.addWindows(&result, id, now)
	}

	result.Health = usageAvailability(result, data.Codex != nil)
	return result
}

func usageAvailability(result provider.UsageResult, hasLimit bool) string {
	// A reset time alone, or quota for another model, cannot establish
	// that the default Codex pool is usable.
	hasCodexQuota := result.Allowed != nil
	for _, win := range result.Windows {
		if win.Pool == "codex" && win.RemainingPercent != nil {
			hasCodexQuota = true
		}
	}
	switch {
	case hasCodexQuota:
		return "ready"
	case result.Plan != "" || result.ResetCredits != nil || hasLimit || len(result.FamilyAllowed) > 0 || len(result.Windows) > 0:
		return "unsupported"
	default:
		return "invalid_response"
	}
}

// WHAM returns additional pools as either a list or a map keyed by limit ID.
func extraPools(raw json.RawMessage) []whamPool {
	var list []whamPool
	if len(raw) == 0 || json.Unmarshal(raw, &list) == nil {
		return list
	}
	var byID map[string]whamPool
	if json.Unmarshal(raw, &byID) != nil {
		return nil
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	list = nil
	for _, id := range ids {
		item := byID[id]
		item.ID = id
		list = append(list, item)
	}
	return list
}

func (limit whamLimit) addWindows(result *provider.UsageResult, pool string, now time.Time) {
	for i, raw := range []*whamWindow{limit.Primary, limit.Secondary} {
		if raw == nil {
			continue
		}
		win := provider.QuotaWindow{Pool: pool, Window: []string{"primary", "secondary"}[i], DurationSeconds: max(raw.Seconds, 0)}
		switch win.DurationSeconds {
		case 5 * 60 * 60:
			win.Window = "short"
		case 7 * 24 * 60 * 60:
			win.Window = "weekly"
		}
		if raw.Used != nil && *raw.Used >= 0 {
			// Rounding here could classify a small positive balance as depleted.
			remaining := max(0, 100-*raw.Used)
			win.RemainingPercent = &remaining
		}
		win.ResetAt = raw.resetAt(now)
		if win.RemainingPercent != nil || win.ResetAt != nil {
			result.Windows = append(result.Windows, win)
		}
	}
}

// SelectionQuota derives ordinary Codex eligibility independently of code
// review or other model pools. Only an explicit five-hour window contributes
// to short-window ranking. Any default window can block selection.
func (Adapter) SelectionQuota(usage provider.UsageResult) provider.SelectionQuota {
	q, _ := quotaForFamily(usage.Windows, "codex", usage.Allowed)
	return q
}

func (w whamWindow) resetAt(now time.Time) *time.Time {
	var epoch int64
	if json.Unmarshal(w.Reset, &epoch) == nil && epoch > 0 {
		if t := utcTime(time.Unix(epoch, 0)); t != nil {
			return t
		}
	}
	var date time.Time
	if json.Unmarshal(w.Reset, &date) == nil && !date.IsZero() {
		return utcTime(date)
	}
	if w.After != nil && *w.After >= 0 && *w.After <= math.MaxInt64/int64(time.Second) {
		return utcTime(now.Add(time.Duration(*w.After) * time.Second))
	}
	return nil
}
