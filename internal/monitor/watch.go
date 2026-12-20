package monitor

import (
	"context"
	"os"
	"time"

	"zss.local/zai/internal/manager"
)

const (
	watchMarker   = "ZAI_MONITOR_WATCH"
	WatchOverride = watchMarker + "=1"
)

func WatchRequested() bool { return os.Getenv(watchMarker) == "1" }

type QuotaWatch interface {
	Poll(home string) bool
	Reset()
}

// WatchRefresh runs on the normal monitor tick. A hint can only advance a
// check deadline. It cannot supply a balance or authorize a switch.
func WatchRefresh(m *manager.Manager, watch QuotaWatch) Refresh {
	var previous manager.WatchTarget
	var nextHint time.Time
	return func(ctx context.Context) (bool, error) {
		features, err := m.Features(ctx)
		if err != nil {
			return false, err
		}
		if !features.LogWatch {
			watch.Reset()
			previous = manager.WatchTarget{}
			return m.MonitorRefresh(ctx)
		}
		target, err := m.UsageWatchTarget(ctx)
		if err != nil || target != previous {
			watch.Reset()
			nextHint = time.Time{}
			previous = target
		}
		if err == nil && target.ID != "" && watch.Poll(target.Home) && !time.Now().Before(nextHint) {
			nextHint = time.Now().Add(time.Minute)
			err = m.ScheduleWatchedUsage(ctx, target)
		}
		// The ordinary scheduler remains independent of file availability.
		ran, refreshErr := m.MonitorRefresh(ctx)
		if refreshErr != nil {
			return ran, refreshErr
		}
		return ran, err
	}
}
