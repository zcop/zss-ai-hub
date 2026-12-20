//go:build linux || darwin

package codex

import (
	"context"
	"errors"
	"time"
)

// ControlDaemon verifies idle threads before stopping a daemon.
func (a Adapter) ControlDaemon(ctx context.Context, home, action string) (string, error) {
	return a.controlDaemon(ctx, home, action, false)
}

func (a Adapter) ForceControlDaemon(ctx context.Context, home, action string) (string, error) {
	if action != "stop" && action != "restart" {
		return "", errors.New("force is only available for daemon stop or restart")
	}
	return a.controlDaemon(ctx, home, action, true)
}

func (a Adapter) controlDaemon(ctx context.Context, home, action string, force bool) (string, error) {
	if action != "start" && action != "stop" && action != "restart" {
		return "", errors.New("invalid Codex daemon action")
	}
	if err := activationHome(home); err != nil {
		return "", err
	}
	if action != "stop" {
		if _, err := a.OpenCredentialStore(home); err != nil {
			return "", err
		}
	}
	check := idleDaemon
	if force {
		check = runningDaemon
	}
	running, err := check(ctx, home)
	if err != nil {
		if errors.Is(err, errDaemonBusy) {
			if action == "start" {
				return "busy", nil // Already running. Leave the turn alone.
			}
			return "busy", err
		}
		return "unknown", err
	}
	if running && action == "start" {
		return "idle", nil
	}
	var stopErr error
	if running {
		stopped, err := a.stopDaemon(home)
		if err != nil && (!stopped || action != "restart") {
			return "unknown", err
		}
		// If stop failed after shutdown, still restore the daemon once for a
		// requested restart. Report the original failure alongside the result.
		stopErr = err
	}
	if action == "stop" {
		return "stopped", nil
	}
	state, startErr := a.startDaemon(ctx, home)
	return state, errors.Join(stopErr, startErr)
}

func (a Adapter) startDaemon(ctx context.Context, home string) (string, error) {
	if err := daemonCommand(home, "start"); err != nil {
		return "unknown", err
	}
	// The native start command can return before its socket is published.
	// Only a responsive listener for this exact home establishes success.
	deadline := time.Now().Add(3 * time.Second)
	for {
		state := a.DaemonState(ctx, home)
		if state == "idle" || state == "busy" {
			return state, nil
		}
		if state != "stopped" || time.Now().After(deadline) || ctx.Err() != nil {
			return state, errors.New("could not verify daemon startup, check zai status daemon")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
