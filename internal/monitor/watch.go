package monitor

import (
	"context"
	"os"
	"slices"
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

// CheckpointWatch extends a quota watcher with file positions that can be
// persisted by the background monitor. Foreground watch commands use the
// same optional methods, while simple providers can remain in-memory only.
type CheckpointWatch interface {
	QuotaWatch
	Load([]manager.LogPosition)
	Positions() []manager.LogPosition
}

// WatchRefresh runs on the normal monitor tick. A hint can only advance a
// check deadline. It cannot supply a balance or authorize a switch.
func WatchRefresh(m *manager.Manager, watch QuotaWatch) Refresh {
	var previous manager.WatchTarget
	var nextHint time.Time
	var checkpointTarget manager.WatchTarget
	var checkpointPositions []manager.LogPosition
	var checkpointLoaded bool
	checkpoint, canCheckpoint := watch.(CheckpointWatch)
	return func(ctx context.Context) (bool, error) {
		features, err := m.Features(ctx)
		if err != nil {
			return false, err
		}
		if !features.LogWatch {
			watch.Reset()
			previous = manager.WatchTarget{}
			checkpointTarget = manager.WatchTarget{}
			checkpointPositions = nil
			checkpointLoaded = false
			return m.MonitorRefresh(ctx)
		}
		target, err := m.UsageWatchTarget(ctx)
		if err != nil || target != previous {
			watch.Reset()
			nextHint = time.Time{}
			previous = target
			checkpointTarget = manager.WatchTarget{}
			checkpointPositions = nil
			checkpointLoaded = false
		}
		if err == nil && target.ID != "" {
			if canCheckpoint && !checkpointLoaded {
				saved, readErr := m.ReadWatchCheckpoint(ctx)
				if readErr != nil {
					return false, readErr
				}
				if saved.Target == target {
					checkpoint.Load(saved.Positions)
					checkpointTarget = saved.Target
					checkpointPositions = append([]manager.LogPosition(nil), saved.Positions...)
				}
				checkpointLoaded = true
			}
			beforePositions := []manager.LogPosition(nil)
			if canCheckpoint {
				beforePositions = append(beforePositions, checkpoint.Positions()...)
			}
			hint := watch.Poll(target.Home)
			// Keep the old cursor when a triggered usage check cannot be
			// scheduled. The next monitor tick must retry the same evidence
			// instead of losing a quota event behind a failed database write.
			if hint && !time.Now().Before(nextHint) {
				nextHint = time.Now().Add(time.Minute)
				err = m.ScheduleWatchedUsage(ctx, target)
				if err != nil {
					if canCheckpoint {
						checkpoint.Load(beforePositions)
					}
					nextHint = time.Time{}
				}
			}
			if canCheckpoint && err == nil {
				positions := checkpoint.Positions()
				if checkpointTarget != target || !slices.Equal(positions, checkpointPositions) {
					if _, saveErr := m.SaveWatchCheckpoint(ctx, target, positions); saveErr != nil {
						return false, saveErr
					}
					checkpointTarget = target
					checkpointPositions = append(checkpointPositions[:0], positions...)
				}
			}
		}
		// The ordinary scheduler remains independent of file availability.
		ran, refreshErr := m.MonitorRefresh(ctx)
		if refreshErr != nil {
			return ran, refreshErr
		}
		return ran, err
	}
}
