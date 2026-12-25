package manager

import (
	"errors"

	"zss.local/zai/internal/manager/provider"
)

// Family names belong to the adapter. Derive them on every catalog read,
// including previews, without changing existing rows or Codex JSON.
func quotaFamilies(adapter Provider) provider.Families {
	if routes, ok := adapter.(provider.QuotaFamilies); ok {
		return routes.Families()
	}
	return provider.Families{Primary: adapter.ID()}
}

func (r *record) setFamilies(adapter Provider) {
	families := quotaFamilies(adapter)
	r.deferWeeklyChecks = families.DeferOnWeeklyDepletion
	if families.CombinedPoolLimits {
		r.poolFamilies, _ = adapter.(provider.QuotaFamilies)
	}
	if families.Primary != r.Provider {
		r.QuotaFamily = families.Primary
	}
}

// PrimaryFamily returns the pool used for ordinary selection and holds.
func (p Profile) PrimaryFamily() string {
	if p.QuotaFamily != "" {
		return p.QuotaFamily
	}
	return p.Provider
}

func (m *Manager) familyAdapter(family string) (provider.QuotaFamilies, error) {
	if adapter, ok := m.provider.(provider.QuotaFamilies); ok && family != "" {
		families := adapter.Families()
		if family == families.Primary || family == families.Alternate {
			return adapter, nil
		}
	}
	return nil, errors.New("unsupported quota family for this provider")
}

// Older snapshots predate separate ranking balances. Only reconstruct
// the primary selection from its own provider windows. Alternate-family
// routing calls FamilyQuota for that family independently.
func (r *record) restoreRankingBalances(adapter Provider) {
	families, ok := adapter.(provider.QuotaFamilies)
	if !ok || r.Quota == nil {
		return
	}
	s := &r.Quota.Selection
	if s.WeeklyRemaining != nil && s.ShortRemaining != nil {
		return
	}
	q, known := families.FamilyQuota(r.Quota, r.PrimaryFamily())
	if !known {
		return
	}
	if s.WeeklyRemaining == nil {
		s.WeeklyRemaining, s.WeeklyResetAt = q.WeeklyRemaining, q.WeeklyResetAt
	}
	if s.ShortRemaining == nil {
		s.ShortRemaining = q.ShortRemaining
	}
}
