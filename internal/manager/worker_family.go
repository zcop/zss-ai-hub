package manager

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
)

var ErrWorkerFamilyHeld = errors.New("the selected profile is on hold for this model family")

func (p SwitchPolicy) includesPool(name string) bool {
	for pool := range strings.SplitSeq(p.Pools, ",") {
		if pool != "" && pool == name {
			return true
		}
	}
	return false
}

// The user selects the monitored families. A chat's model identifies
// the affected quota on failure, but never changes this setting.
func (r record) workerFamilyMatches(policy SwitchPolicy, requested string) bool {
	if policy.Pools == "" {
		return requested == r.PrimaryFamily()
	}
	return policy.includesPool(requested)
}

// PrepareWorkerTurn applies the saved policy before taking the shared
// turn lock. Verify the selection again under that lock before delivery.
func (m *Manager) PrepareWorkerTurn(ctx context.Context, family string) (string, error) {
	if _, ok := m.provider.(provider.Worker); !ok {
		return "", errors.New("provider has no native worker")
	}
	if family != "" {
		if _, err := m.familyAdapter(family); err != nil {
			return "", err
		}
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	current, err := m.active(tx)
	if err != nil {
		return "", err
	}
	if current.busy(time.Now()) {
		return "", ErrProfileBusy
	}
	policy, err := m.readPolicy(tx)
	if err != nil {
		return "", err
	}
	pending, err := current.workerCheckDue(tx, policy, time.Now())
	if err != nil {
		return "", err
	}
	if pending {
		// An overlapping turn may have renewed the same login while
		// this signal waited. Persist the rotation so an obsolete
		// signal cannot block every subsequent attempt.
		if _, err := m.validatedSnapshot(current); err != nil {
			check := m.observe(&current)
			if err := current.saveObservation(tx); err != nil {
				return "", err
			}
			if err := errors.Join(check, tx.Commit()); err != nil {
				return "", err
			}
			return "", ErrProfileBusy
		}
		// Release the transaction before claiming the usage lease. A
		// successful check may change the active profile, so read it again.
		tx.Rollback()
		if err := m.checkWorkerUsage(ctx, current.ID); err != nil && !errors.Is(err, errNoWorkerCheck) {
			return "", err
		}
		return "", ErrProfileBusy
	}
	result, err := m.applySwitchEvaluation(ctx, tx, current, policy, false, SwitchOptions{}, WatchTarget{})
	return result.ActiveID, err
}

// Worker profiles share one provider selection. Project the last applied
// family onto all candidates without rewriting their provider snapshots.
func (r *record) setWorkerFamily(adapter Provider, family string) error {
	if _, ok := adapter.(provider.Worker); !ok {
		return nil
	}
	routes, ok := adapter.(provider.QuotaFamilies)
	if !ok || family == "" || family != routes.Families().Primary && family != routes.Families().Alternate {
		return errors.New("unsupported worker quota family")
	}
	r.QuotaFamily = family
	r.workerAlternate = family == routes.Families().Alternate
	if r.Quota != nil {
		r.Quota.Selection, _ = routes.FamilyQuota(r.Quota, family)
	}
	return nil
}

func (m *Manager) selectWorkerFamily(tx *sql.Tx, r *record, family string) error {
	policy, err := m.readPolicy(tx)
	if err != nil {
		return err
	}
	if policy.Pools != "" || r.PrimaryFamily() == family {
		return nil
	}
	if err := r.setWorkerFamily(m.provider, family); err != nil {
		return err
	}
	return saveWorkerFamily(tx, m.provider.ID(), family)
}

func saveWorkerFamily(tx *sql.Tx, providerID, family string) error {
	_, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, providerID+".worker_family", family)
	return err
}
