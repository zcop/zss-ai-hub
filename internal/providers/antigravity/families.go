package antigravity

import (
	"strings"

	"zss.local/zai/internal/manager/provider"
)

// Only explicit native model IDs identify a quota family. Never substitute
// a different model or guess what the CLI's default alias will select.
func ModelFamily(model string) string {
	prefix, suffix, ok := strings.Cut(strings.ToLower(model), "-")
	if !ok || suffix == "" {
		return ""
	}
	switch prefix {
	case "gemini":
		return "gemini"
	case "claude", "gpt":
		return "other"
	}
	return ""
}

func (Adapter) Families() provider.Families {
	return provider.Families{Primary: "gemini", Alternate: "other", CombinedPoolLimits: true}
}
func (Adapter) SupportsFamilyAuth(mode string) bool { return mode == "google_oauth" }

func (a Adapter) SelectionQuota(result provider.UsageResult) provider.SelectionQuota {
	q, _ := a.FamilyQuota(&provider.Quota{Windows: result.Windows}, "gemini")
	return q
}

// Both native limits must have dated evidence for automatic selection.
// A confirmed zero still blocks the family even if another limit is absent.
func (Adapter) FamilyQuota(q *provider.Quota, family string) (provider.SelectionQuota, bool) {
	var s provider.SelectionQuota
	var short, weekly bool
	if q != nil {
		for _, w := range q.Windows {
			if w.Pool != family {
				continue
			}
			if w.RemainingPercent == nil || w.ResetAt == nil {
				s.Incomplete = true
				continue
			}
			short = short || w.Window == "short"
			weekly = weekly || w.Window == "weekly"
			if s.ValidUntil == nil || w.ResetAt.Before(*s.ValidUntil) {
				s.ValidUntil = w.ResetAt
			}
			if w.Window == "weekly" && (s.WeeklyRemaining == nil || *w.RemainingPercent < *s.WeeklyRemaining) {
				s.WeeklyRemaining, s.WeeklyResetAt = w.RemainingPercent, w.ResetAt
			}
			if w.Window == "short" && (s.ShortRemaining == nil || *w.RemainingPercent < *s.ShortRemaining) {
				s.ShortRemaining = w.RemainingPercent
			}
			if s.Remaining == nil || *w.RemainingPercent < *s.Remaining {
				s.Remaining = w.RemainingPercent
			}
			if *w.RemainingPercent == 0 {
				s.Exhausted = true
				if s.ResetAt == nil || w.ResetAt.After(*s.ResetAt) {
					s.ResetAt = w.ResetAt
				}
			}
		}
	}
	s.Incomplete = s.Incomplete || !short || !weekly
	return s, !s.Incomplete
}
