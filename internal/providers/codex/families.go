package codex

import (
	"math"
	"slices"

	"zss.local/zai/internal/manager/provider"
)

func (Adapter) Families() provider.Families {
	return provider.Families{Primary: "codex", Alternate: "review", DeferOnWeeklyDepletion: true}
}

func canonicalPool(id string) string {
	if id == "code_review" {
		return "review"
	}
	return id
}

func recordReviewAllowance(result *provider.UsageResult, allowed *bool, reached bool) {
	if allowed == nil && !reached {
		return
	}
	// Both provider aliases can be present. Never replace an explicit
	// denial with an affirmative observation from the other key.
	if existing, ok := result.FamilyAllowed["review"]; ok && !existing {
		return
	}
	result.FamilyAllowed = map[string]bool{"review": allowed != nil && *allowed && !reached}
}

// A successful direct response may contain only Review. The fallback supplies
// ordinary quota. Keep distinct pool IDs and reset times so neither source
// can hide the other's limiting balance or an expired observation.
func retainReview(fallback *provider.UsageResult, direct provider.UsageResult) {
	if allowed, ok := direct.FamilyAllowed["review"]; ok {
		recordReviewAllowance(fallback, &allowed, false)
	}
	for _, w := range direct.Windows {
		if canonicalPool(w.Pool) != "review" {
			continue
		}
		i := slices.IndexFunc(fallback.Windows, func(other provider.QuotaWindow) bool {
			return other.Pool == w.Pool && other.Window == w.Window && other.DurationSeconds == w.DurationSeconds &&
				(other.ResetAt == w.ResetAt || other.ResetAt != nil && w.ResetAt != nil && other.ResetAt.Equal(*w.ResetAt))
		})
		if i < 0 {
			fallback.Windows = append(fallback.Windows, w)
		} else if lowerBalance(w.RemainingPercent, fallback.Windows[i].RemainingPercent) {
			fallback.Windows[i] = w
		}
	}
}

func lowerBalance(value, previous *float64) bool {
	return value != nil && (previous == nil || *value < *previous)
}

// FamilyQuota is for explicit route requests. Only an affirmative allowance
// or measured balance in this family can establish availability. The normal
// manager health and selection fields continue to describe ordinary Codex.
func (Adapter) FamilyQuota(q *provider.Quota, family string) (provider.SelectionQuota, bool) {
	if q == nil || family != "codex" && family != "review" {
		return provider.SelectionQuota{}, false
	}
	if family == "codex" {
		return quotaForFamily(q.Windows, family, q.Allowed)
	}
	if allowed, ok := q.FamilyAllowed[family]; ok {
		return quotaForFamily(q.Windows, family, &allowed)
	}
	return quotaForFamily(q.Windows, family, nil)
}

func quotaForFamily(windows []provider.QuotaWindow, family string, allowed *bool) (provider.SelectionQuota, bool) {
	known := allowed != nil
	selection := provider.SelectionQuota{Exhausted: known && !*allowed}
	for _, w := range windows {
		if canonicalPool(w.Pool) != family {
			continue
		}
		if w.ResetAt != nil && (selection.ValidUntil == nil || w.ResetAt.Before(*selection.ValidUntil)) {
			selection.ValidUntil = w.ResetAt
		}
		v := w.RemainingPercent
		// More than one ID may describe the same family. Order must not
		// turn a low or depleted reading into an eligible account.
		if w.Window == "short" && lowerBalance(v, selection.Remaining) {
			selection.Remaining, selection.ResetAt = v, w.ResetAt
		}
		if w.Window == "weekly" && lowerBalance(v, selection.WeeklyRemaining) {
			selection.WeeklyRemaining, selection.WeeklyResetAt = v, w.ResetAt
		}
		if v == nil {
			continue
		}
		if math.IsNaN(*v) || *v < 0 || *v > 100 {
			return provider.SelectionQuota{Exhausted: true}, false
		}
		known = true
		if *v == 0 {
			selection.Exhausted = true
		}
	}
	return selection, known
}
