package manager

import (
	"database/sql"
	"strings"
	"time"
)

// The relay observation is independent of the usage snapshot and is
// invalidated by the catalog on any change to the credential file.
const workerQuotaPrefix = "worker_quota_"

func workerQuotaEnabled(tx *sql.Tx, p SwitchPolicy) (bool, error) {
	if p.Mode != "auto" || p.QuotaPaused {
		return false, nil
	}
	return workerAutoRefresh(tx)
}

func (r record) rejectedWorkerFamilies() []string {
	if r.poolFamilies == nil || r.Relay == nil || !r.Active {
		return nil
	}
	name, ok := strings.CutPrefix(r.Relay.Health, workerQuotaPrefix)
	if !ok {
		return nil
	}
	f := r.poolFamilies.Families()
	switch name {
	case f.Primary, f.Alternate:
		return []string{name}
	case "both":
		return []string{f.Primary, f.Alternate}
	}
	return nil
}

func (r record) pendingWorkerQuota(p SwitchPolicy, now time.Time) bool {
	if !r.uncheckedWorkerSignal(now) {
		return false
	}
	for _, family := range r.rejectedWorkerFamilies() {
		if r.workerFamilyMatches(p, family) {
			return true
		}
	}
	return false
}

// A completed login probe settles its signal even if a disconnect forced
// us to keep an older balance. Only a fresh zero can confirm a quota error.
func (r *record) finishWorkerCheck(tx *sql.Tx, started, now time.Time) error {
	if r.Relay != nil && r.Relay.Health == workerAuthCheck && !started.Before(r.Relay.CheckedAt) {
		return r.clearWorkerSignal(tx)
	}
	families := r.rejectedWorkerFamilies()
	if len(families) == 0 {
		return nil
	}
	if started.Before(r.Relay.CheckedAt) || now.Sub(r.Relay.CheckedAt) >= failureBindingLifetime ||
		!r.freshQuota(now) || !r.Live.CheckedAt.Equal(now) || r.Live.Health != "ready" {
		return r.clearWorkerSignal(tx)
	}
	policy, err := providerPolicy(tx, r.Provider)
	if err != nil {
		return err
	}
	enabled, err := workerQuotaEnabled(tx, policy)
	if err != nil {
		return err
	}
	if !enabled {
		return r.clearWorkerSignal(tx)
	}
	for _, family := range families {
		q, _ := r.poolFamilies.FamilyQuota(r.Quota, family)
		if !r.workerFamilyMatches(policy, family) || !q.Exhausted || q.ValidUntil == nil || !q.ValidUntil.After(now) {
			continue
		}
		// ALL permits a standby with only one usable family. Require
		// that one to be the rejected family, including on later
		// monitor ticks. The set of watched pools stays unchanged.
		if policy.Match == "all" && policy.Pools != "" && r.PrimaryFamily() != family {
			if err := r.setWorkerFamily(r.poolFamilies, family); err != nil {
				return err
			}
			if err := saveWorkerFamily(tx, r.Provider, family); err != nil {
				return err
			}
		}
		return saveRelay(tx, r, UsageResult{Health: workerQuotaPrefix + family}, now)
	}
	return r.clearWorkerSignal(tx)
}

func (r *record) clearWorkerSignal(tx *sql.Tx) error {
	r.Relay = nil
	_, err := tx.Exec("DELETE FROM relay_checks WHERE profile_id=?", r.ID)
	return err
}

func (r record) confirmedWorkerQuota(p SwitchPolicy, now time.Time) bool {
	if r.Relay == nil || !r.freshQuota(now) || r.Live.Health != "ready" || !r.Relay.CheckedAt.Equal(r.Live.CheckedAt) {
		return false
	}
	for _, family := range r.rejectedWorkerFamilies() {
		if r.workerFamilyMatches(p, family) {
			return true
		}
	}
	return false
}

func (r record) workerQuotaReason(p SwitchPolicy, now time.Time) string {
	if r.familyHeld(r.PrimaryFamily(), now) {
		return "quota"
	}
	if !r.Enabled || r.cooling(now) || r.Status != "saved" || r.ExpiresAt != nil && !r.ExpiresAt.After(now) {
		return ""
	}
	if p.Pools != "" {
		if !p.evaluateCachedPools(r, now).Triggered {
			return ""
		}
		if r.confirmedWorkerQuota(p, now) {
			return "worker_quota"
		}
		return "pool_quota"
	}
	if r.confirmedWorkerQuota(p, now) {
		return "worker_quota"
	}
	if r.familyThreshold(p) > 0 && r.freshQuota(now) && r.Live.Health == "ready" &&
		(r.Quota.Selection.ValidUntil == nil || r.Quota.Selection.ValidUntil.After(now)) &&
		(!r.Quota.Selection.Incomplete || r.Quota.Selection.Exhausted) && r.lowBalance(p) {
		return "quota"
	}
	return ""
}
