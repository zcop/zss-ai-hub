//go:build unix

package codex

import (
	"context"
	"encoding/json"

	"zss.local/zai/internal/manager/provider"
)

func (Adapter) DaemonThreads(ctx context.Context, home string) provider.DaemonStatus {
	if !validDaemonHome(home) {
		return provider.DaemonStatus{Status: "unknown"}
	}
	var counts provider.DaemonThreadCounts
	running, err := inspectDaemon(ctx, home, func(rpc *daemonRPC) error {
		var err error
		counts, err = rpc.countThreads(home)
		return err
	})
	if err != nil {
		return provider.DaemonStatus{Status: "unknown"}
	}
	status := "stopped"
	if running {
		status = "idle"
		if counts.Active > 0 || counts.Waiting > 0 {
			status = "busy"
		}
	}
	return provider.DaemonStatus{Status: status, Threads: &counts}
}

func (d *daemonRPC) countThreads(home string) (provider.DaemonThreadCounts, error) {
	var counts provider.DaemonThreadCounts
	seen := make(map[string]bool)
	err := d.walkThreads(home, func(thread daemonThread) error {
		if seen[thread.ID] {
			return errDaemonUnknown
		}
		seen[thread.ID] = true
		counts.Loaded++
		if thread.Status.Type != "active" {
			return nil
		}
		waiting, err := thread.waiting()
		if err != nil {
			return err
		}
		if waiting {
			counts.Waiting++
		} else {
			counts.Active++
		}
		return nil
	})
	if err != nil {
		return provider.DaemonThreadCounts{}, err
	}
	return counts, nil
}

func (thread daemonThread) waiting() (bool, error) {
	var flags []string
	if raw := thread.Status.ActiveFlags; len(raw) > 0 && json.Unmarshal(raw, &flags) != nil {
		return false, errDaemonUnknown
	}
	for _, flag := range flags {
		switch flag {
		case "waitingOnApproval", "waitingOnUserInput":
		default:
			return false, errDaemonUnknown
		}
	}
	return len(flags) > 0, nil
}
