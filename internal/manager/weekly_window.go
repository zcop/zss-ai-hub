package manager

import (
	"context"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

// WeeklyWindowResult describes one explicit start attempt. Errors are reduced
// to safe, user-facing reasons by the caller and never contain provider output.
type WeeklyWindowResult struct {
	Account Profile `json:"account"`
	Outcome string  `json:"outcome"` // started, skipped, failed
	Reason  string  `json:"reason,omitempty"`
}

type WeeklyWindowReport struct {
	Results []WeeklyWindowResult `json:"results"`
}

const weeklyStartRetryInterval = time.Hour

// NeedsWeeklyStart reports the narrow case where a provider has returned a
// full five-hour balance and a positive weekly balance without a weekly reset.
// A missing weekly window is not enough evidence that this account has one.
func (p Profile) NeedsWeeklyStart(now time.Time) bool {
	if p.Provider != "codex" || !p.Enabled || p.Status != "saved" || p.Health != "ready" || p.Quota == nil || p.Live == nil || p.Live.CheckedAt.After(now) {
		return false
	}
	var short, weekly *QuotaWindow
	for i := range p.Quota.Windows {
		w := &p.Quota.Windows[i]
		if w.Pool != p.PrimaryFamily() {
			continue
		}
		switch w.Window {
		case "short":
			short = w
		case "weekly":
			weekly = w
		}
	}
	return short != nil && short.RemainingPercent != nil && *short.RemainingPercent == 100 &&
		weekly != nil && weekly.RemainingPercent != nil && *weekly.RemainingPercent > 0 &&
		(weekly.ResetAt == nil || weekly.ResetAt.IsZero())
}

// StartWeeklyWindows explicitly starts all eligible idle Codex profiles. It
// never changes the active profile or evaluates automatic switching.
func (m *Manager) StartWeeklyWindows(ctx context.Context) (WeeklyWindowReport, error) {
	starter, ok := m.provider.(provider.WeeklyWindowStarter)
	if !ok {
		return WeeklyWindowReport{}, errors.New("starting an idle weekly window is unsupported on this platform")
	}
	records, err := m.records(m.db, false)
	if err != nil {
		return WeeklyWindowReport{}, err
	}
	now := time.Now().UTC()
	report := WeeklyWindowReport{Results: make([]WeeklyWindowResult, 0)}
	for _, candidate := range records {
		view := candidate.displayAt(now)
		if !view.NeedsWeeklyStart(now) || !candidate.weeklyStart.IsZero() && now.Sub(candidate.weeklyStart) < weeklyStartRetryInterval {
			continue
		}
		result := WeeklyWindowResult{Account: view}
		route, routeErr := m.proxyRoute(ctx, m.db, candidate.ID)
		if errors.Is(routeErr, proxy.ErrProxyUnavailable) || route.Proxy != nil {
			result.Outcome, result.Reason = "skipped", "profile requires an available relay route"
			report.Results = append(report.Results, result)
			continue
		}
		if routeErr != nil {
			result.Outcome, result.Reason = "failed", "route check failed"
			report.Results = append(report.Results, result)
			continue
		}
		job, err := m.claimUsageForProfile(ctx, "", candidate.ID, false, nil)
		if err != nil {
			result.Outcome, result.Reason = "skipped", weeklyWindowReason(err)
			report.Results = append(report.Results, result)
			continue
		}
		// Release the short lease before the isolated client runs and also on
		// every failure path. The follow-up quota read needs to claim its own
		// lease, and a failed ping must not leave the profile busy for two
		// minutes.
		clearJob := func() {
			_, _ = m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", job.record.ID, job.token)
		}
		clearJob()
		if _, err := m.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
			candidate.Provider+".weekly_start."+candidate.ID, now.Format(time.RFC3339Nano)); err != nil {
			clearJob()
			result.Outcome, result.Reason = "failed", "could not schedule retry"
			report.Results = append(report.Results, result)
			continue
		}
		if err := starter.StartWeeklyWindow(ctx, job.record.home, job.raw); err != nil {
			clearJob()
			result.Outcome, result.Reason = "failed", "ping failed"
			report.Results = append(report.Results, result)
			continue
		}
		clearJob()
		updated, err := m.CheckUsageByID(ctx, candidate.ID)
		if err != nil {
			result.Outcome, result.Reason = "failed", "quota refresh failed"
		} else {
			result.Account, result.Outcome = updated, "started"
		}
		report.Results = append(report.Results, result)
	}
	return report, nil
}

func weeklyWindowReason(err error) string {
	switch {
	case errors.Is(err, ErrProfileBusy):
		return "profile busy"
	case errors.Is(err, ErrProfileUnavailable):
		return "profile unavailable"
	case errors.Is(err, ErrUsageDiscarded):
		return "profile changed"
	default:
		return "profile unavailable"
	}
}
