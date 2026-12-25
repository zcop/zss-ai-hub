package manager

import (
	"context"
	"database/sql"
	"time"
)

// SwitchPreview evaluates cached observations only. SwitchNext and automatic
// selection recheck the winning file before committing a change.
type SwitchPreview struct {
	Policy    SwitchPolicy `json:"policy"`
	Family    string       `json:"family,omitempty"`
	Active    string       `json:"active,omitempty"`
	Candidate string       `json:"candidate,omitempty"`
	Automatic bool         `json:"would_switch_automatically"`
	Reason    string       `json:"reason"`
}

func (m *Manager) PreviewSwitch(ctx context.Context) (SwitchPreview, error) {
	snapshot, err := m.DashboardSnapshot(ctx)
	return snapshot.Preview, err
}

// DashboardSnapshot pairs the cached switch decision with the profiles it
// evaluated. EligibleIDs includes every selectable standby, even those
// ranked after CandidateID. IDs stay stable across display name changes.
type DashboardSnapshot struct {
	AutoStart   bool
	Profiles    []Profile
	Preview     SwitchPreview
	CandidateID string
	EligibleIDs map[string]bool `json:"-"`
}

// DashboardSnapshot reads only catalog state. Use one read transaction and
// clock instant so expiring observations agree with the displayed candidate.
func (m *Manager) DashboardSnapshot(ctx context.Context) (DashboardSnapshot, error) {
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DashboardSnapshot{}, err
	}
	defer tx.Rollback()
	return m.dashboardSnapshot(ctx, tx)
}

// DashboardWithLastSwitch reads the provider's latest committed switch and
// account state together so a concurrent switch cannot split the two views.
func (m *Manager) DashboardWithLastSwitch(ctx context.Context) (DashboardSnapshot, *SwitchEvent, error) {
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DashboardSnapshot{}, nil, err
	}
	defer tx.Rollback()
	snapshot, err := m.dashboardSnapshot(ctx, tx)
	if err != nil {
		return DashboardSnapshot{}, nil, err
	}
	events, err := m.readSwitchHistory(ctx, tx, 1)
	if err != nil || len(events) == 0 {
		return snapshot, nil, err
	}
	return snapshot, &events[0], nil
}

func (m *Manager) dashboardSnapshot(ctx context.Context, tx *sql.Tx) (DashboardSnapshot, error) {
	autoStart, err := readAutoStart(ctx, tx)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	policy, err := m.readPolicy(tx)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	records, err := m.records(tx, false)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	now := time.Now()
	snapshot := DashboardSnapshot{
		AutoStart:   autoStart,
		Profiles:    make([]Profile, len(records)),
		EligibleIDs: make(map[string]bool),
	}
	var current record
	for _, r := range records {
		if r.Active {
			current = r
			break
		}
	}
	relay := m.relayActive()
	requireProxy, err := m.standbyNeedsProxy(ctx, tx, current.ID, policy)
	if err != nil {
		return DashboardSnapshot{}, err
	}
	for i, r := range records {
		snapshot.Profiles[i] = r.displayAt(now)
		if r.eligibleStandby(current.Name, policy, now) {
			usable, err := m.proxyStandbyEligible(ctx, tx, r.ID, relay, requireProxy)
			if err != nil {
				return DashboardSnapshot{}, err
			}
			if usable {
				snapshot.EligibleIDs[r.ID] = true
			} else {
				records[i].Enabled = false
			}
		}
	}
	preview := SwitchPreview{Policy: policy, Active: current.Name, Family: current.QuotaFamily}
	if best := bestStandby(records, current.Name, policy, now); best >= 0 {
		preview.Candidate = records[best].Name
		snapshot.CandidateID = records[best].ID
	}
	preview.Reason, preview.Automatic = m.automaticTrigger(current, policy, now, relay)
	if preview.Automatic && preview.Candidate == "" {
		preview.Reason, preview.Automatic = "no_standby", false
	}
	snapshot.Preview = preview
	return snapshot, nil
}
