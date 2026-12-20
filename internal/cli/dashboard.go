package cli

import (
	"context"
	"encoding/json"
	"io"
	"runtime"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/relay"
	"zss.local/zai/internal/ui"
)

// The dashboard adds presentation fields to copies of each account. The
// regular accounts command keeps its original manager roles and schema.
type dashboardAccount struct {
	manager.Profile
	Label    string `json:"label"`
	Cached   bool   `json:"cached"`
	Eligible bool   `json:"eligible"`
	Next     bool   `json:"next"`
}

type dashboardResult struct {
	AutoStart         bool                  `json:"auto_start"`
	Accounts          []dashboardAccount    `json:"accounts"`
	Policy            manager.SwitchPolicy  `json:"policy"`
	Preview           manager.SwitchPreview `json:"preview"`
	LastSwitch        *manager.SwitchEvent  `json:"last_switch,omitempty"`
	AGYPolicy         manager.SwitchPolicy  `json:"agy_policy"`
	AGYPreview        manager.SwitchPreview `json:"agy_preview"`
	AGYLastSwitch     *manager.SwitchEvent  `json:"agy_last_switch,omitempty"`
	MonitorRunning    bool                  `json:"monitor_running"`
	RelayRunning      bool                  `json:"relay_running"`
	RelayClients      int                   `json:"relay_clients"`
	RelayRequests     int                   `json:"relay_requests"`
	MonitorStatus     string                `json:"monitor_status"`
	MonitorWatch      bool                  `json:"monitor_watch"`
	MonitorForeground bool                  `json:"monitor_foreground,omitempty"`
	MonitorError      string                `json:"monitor_error,omitempty"`
	RelayStatus       string                `json:"relay_status"`
	RelayTemporary    bool                  `json:"relay_temporary,omitempty"`
	RelayProxy        bool                  `json:"relay_proxy,omitempty"`
	SwitchSupported   bool                  `json:"switch_supported"`
}

func dashboardJSON(ctx context.Context, out io.Writer) error {
	m, err := codexManager()
	if err != nil {
		return err
	}
	defer m.Close()
	snapshot, lastSwitch, err := m.DashboardWithLastSwitch(ctx)
	if err != nil {
		return err
	}
	agy, err := manager.New(m.Root(), antigravity.Adapter{})
	if err != nil {
		return err
	}
	defer agy.Close()
	agySnapshot, agyLastSwitch, err := agy.DashboardWithLastSwitch(ctx)
	if err != nil {
		return err
	}
	result := dashboardResult{
		AutoStart:       snapshot.AutoStart,
		Accounts:        make([]dashboardAccount, 0, len(snapshot.Profiles)+len(agySnapshot.Profiles)),
		AGYPolicy:       agySnapshot.Preview.Policy,
		AGYPreview:      agySnapshot.Preview,
		AGYLastSwitch:   agyLastSwitch,
		Policy:          snapshot.Preview.Policy,
		Preview:         snapshot.Preview,
		LastSwitch:      lastSwitch,
		MonitorStatus:   "unknown",
		RelayStatus:     "unknown",
		SwitchSupported: runtime.GOOS == "linux" || runtime.GOOS == "darwin",
	}
	now := time.Now()
	result.appendProfiles(snapshot, now)
	result.appendProfiles(agySnapshot, now)

	// Local leases are independent of the account catalog. Keep the
	// dashboard usable even if a service cannot be inspected.
	if !result.SwitchSupported {
		result.MonitorStatus, result.RelayStatus = "unsupported", "unsupported"
		return json.NewEncoder(out).Encode(result)
	}
	if state, err := monitor.Status(m.Root()); err == nil {
		result.MonitorStatus = state.Status
		result.MonitorRunning = state.Status == "running"
		result.MonitorWatch, result.MonitorError = state.Watch, state.LastError
		result.MonitorForeground = state.Foreground
	}
	if state, err := relay.Status(m.Root()); err == nil {
		result.RelayRunning = state.Status == "running"
		result.RelayStatus = state.Status
		result.RelayClients, result.RelayRequests = state.Clients, state.ActiveRequests
		result.RelayTemporary = state.Temporary
		result.RelayProxy = state.Proxy
	}
	return json.NewEncoder(out).Encode(result)
}

// Resolve the next standby and dashboard roles within each provider's own pool.
func (r *dashboardResult) appendProfiles(snapshot manager.DashboardSnapshot, now time.Time) {
	for _, p := range snapshot.Profiles {
		role := ui.DashboardRole(p, snapshot.EligibleIDs[p.ID])
		p.Role = role.String()
		r.Accounts = append(r.Accounts, dashboardAccount{
			Profile:  p,
			Label:    ui.HealthLabel(p, now),
			Cached:   ui.CachedQuota(p),
			Eligible: role == ui.RoleStandby,
			Next:     role == ui.RoleStandby && p.ID == snapshot.CandidateID,
		})
	}
}
