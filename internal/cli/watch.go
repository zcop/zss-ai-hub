package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/codex"
)

type watchResult struct {
	Event           bool   `json:"quota_event"`
	Outcome         string `json:"outcome"`
	Active          string `json:"active,omitempty"`
	Switched        bool   `json:"switched"`
	RestartRequired bool   `json:"restart_required"`
}

func quotaWatchCommand(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	usage := errors.New("usage: zai start monitor --watch --foreground [--provider codex|agy] [--once] [--no-rotate] [--poll 1s] [--json]")
	interval := time.Second
	providerName := "codex"
	seen := make(map[string]bool)
	for i := 0; i < len(args); i++ {
		flag := args[i]
		if seen[flag] {
			return usage
		}
		seen[flag] = true
		switch flag {
		case "--watch", "--foreground", "--once", "--no-rotate":
		case "--provider":
			i++
			if i == len(args) || args[i] != "codex" && args[i] != "agy" {
				return usage
			}
			providerName = args[i]
		case "--poll":
			i++
			if i == len(args) {
				return usage
			}
			var err error
			interval, err = time.ParseDuration(args[i])
			if err != nil || interval < 250*time.Millisecond || interval > time.Minute {
				return errors.New("choose a poll interval from 250ms to 1m")
			}
		default:
			return usage
		}
	}
	if !seen["--watch"] || !seen["--foreground"] && !seen["--once"] {
		return usage
	}
	var m *manager.Manager
	var cursor monitor.CheckpointWatch
	var err error
	if providerName == "agy" {
		m, err = (agyCommands{}).openManager()
		cursor = &antigravity.QuotaLogWatch{}
	} else {
		m, err = codexManager()
		cursor = &codex.QuotaLogWatch{}
	}
	if err != nil {
		return err
	}
	defer m.Close()
	poll := func(ctx context.Context) error {
		features, err := m.Features(ctx)
		if err != nil {
			return err
		}
		if !features.LogWatch {
			return errors.New("enable log watching with zai enable features log-watch")
		}
		saved, err := m.ReadWatchCheckpoint(ctx)
		if err != nil {
			return err
		}
		result := watchResult{Outcome: "no_event", RestartRequired: saved.RestartRequired}
		target, err := m.UsageWatchTarget(ctx)
		if err != nil {
			return err
		}
		switch {
		case target.ID == "":
			result.Outcome = "no_standalone_profile"
		case saved.RestartRequired && !seen["--no-rotate"]:
			result.Outcome = "restart_required"
		default:
			if saved.Target == target {
				cursor.Load(saved.Positions)
			} else {
				cursor.Reset()
			}
			beforePositions := append([]manager.LogPosition(nil), cursor.Positions()...)
			result.Event = cursor.Poll(target.Home)
			if result.Event {
				result.Outcome = "observed"
			}
			if result.Event && !seen["--no-rotate"] {
				evaluation, err := m.CheckWatchedUsage(ctx, target)
				switch {
				case errors.Is(err, manager.ErrProfileBusy):
					result.Outcome = "check_delayed"
					cursor.Load(beforePositions)
				case errors.Is(err, manager.ErrUsageDiscarded):
					result.Outcome = "selection_changed"
				case err != nil && evaluation.Reason == "":
					return err
				default:
					result.Outcome, result.Active, result.Switched = evaluation.Reason, evaluation.Active, evaluation.Switched
				}
			}
			positions := cursor.Positions()
			if result.Outcome != "check_delayed" && (result.Switched || saved.Target != target || !slices.Equal(saved.Positions, positions)) {
				saved, err = m.SaveWatchCheckpoint(ctx, target, positions)
				if err != nil {
					return err
				}
				result.RestartRequired = saved.RestartRequired
			}
		}
		if seen["--once"] || result.Event && result.Outcome != "check_delayed" {
			if asJSON {
				return json.NewEncoder(out).Encode(result)
			}
			_, err = fmt.Fprintf(out, "Quota watch %s\tActive %s\tRestart required %t\n",
				result.Outcome, displayName(result.Active), result.RestartRequired)
			return err
		}
		return nil
	}
	return monitor.RunWatch(ctx, m.Root(), interval, seen["--once"], poll)
}

func (c codexCommands) acknowledgeWatch(ctx context.Context, out io.Writer, asJSON bool) error {
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	if err := m.AcknowledgeWatchRestart(ctx); err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(struct {
			RestartRequired bool `json:"restart_required"`
		}{false})
	}
	_, err = fmt.Fprintln(out, "Quota watch restart acknowledged.")
	return err
}
