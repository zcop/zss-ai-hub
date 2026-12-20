// Package services coordinates the optional relay and usage monitor.
// Their individual leases, control protocols and processes stay independent.
package services

import (
	"context"
	"errors"
	"fmt"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
)

type State struct {
	Monitor monitor.State `json:"monitor,omitzero"`
	Relay   relay.State   `json:"relay,omitzero"`
}

var ErrStartupChanged = errors.New("automatic startup changed, review the setting and retry")

type Options struct {
	Watch bool
	// A prompt must not expand a single-service start into a joint start
	// because another client changed the preference before confirmation.
	ExpectedAutoStart *bool
}

// Start returns the services requested, including an extra service started
// through auto-start. Leaving a working relay alive on partial failure avoids
// disrupting existing clients. Start can safely be retried.
func Start(ctx context.Context, m *manager.Manager, target string, opts Options) (State, error) {
	var state State
	if target != "both" && target != "monitor" && target != "relay" {
		return state, errors.New("unknown service")
	}
	if opts.Watch && target != "monitor" {
		return state, errors.New("only start monitor accepts --watch")
	}
	if target != "both" {
		auto, err := m.AutoStart(ctx)
		if err != nil {
			return state, err
		}
		if opts.ExpectedAutoStart != nil && *opts.ExpectedAutoStart != auto {
			return state, ErrStartupChanged
		}
		if auto {
			target = "both"
		}
	}
	features, err := m.Features(ctx)
	if err != nil {
		return state, err
	}
	if opts.Watch && !features.LogWatch {
		return state, errors.New("enable log watching with zai enable features log-watch")
	}
	if target != "monitor" && !features.Proxy {
		return state, errors.New("enable the proxy and relay with zai enable features proxy")
	}
	// Resolve any relative CODEX_HOME before either worker changes directory.
	home, err := m.DefaultHome()
	if err != nil {
		return state, err
	}
	if target == "both" && opts.Watch {
		if current, err := monitor.Status(m.Root()); err != nil {
			return state, err
		} else if current.Status == "running" && !current.Watch {
			return state, errors.New("stop the existing monitor before enabling --watch")
		}
	}
	if target != "monitor" {
		if linked, linkErr := (codex.Adapter{}).LinkedLegacyProxy(home); linkErr == nil && linked {
			worker, inspectErr := relay.Status(m.Root())
			if inspectErr != nil {
				return state, inspectErr
			}
			if !worker.Proxy {
				return state, errors.New("unlink the legacy proxy with zai disable proxy before starting the HTTPS relay")
			}
		}
		state.Relay, err = relay.Start(ctx, m.Root(), home)
		if err != nil && !(target == "both" && errors.Is(err, relay.ErrProxyRunning) && state.Relay.Status == "running") {
			return state, fmt.Errorf("start HTTPS relay: %w", err)
		}
		if state.Relay.Status != "running" {
			return state, errors.New("relay is stopping, retry after it stops")
		}
	}
	if target != "relay" {
		overrides := []string{"CODEX_HOME=" + home}
		if opts.Watch {
			overrides = append(overrides, monitor.WatchOverride)
		}
		state.Monitor, err = monitor.Start(ctx, m.Root(), overrides...)
		if err == nil && state.Monitor.Status != "running" {
			err = errors.New("monitor is stopping, retry after it stops")
		}
		if err == nil && opts.Watch && !state.Monitor.Watch {
			err = errors.New("stop the existing monitor before enabling --watch")
		}
		if err != nil && state.Relay.Status == "running" {
			if state.Relay.Proxy {
				return state, fmt.Errorf("linked proxy running, could not start monitor: %w", err)
			}
			return state, fmt.Errorf("HTTPS relay running, could not start monitor: %w", err)
		}
	}
	return state, err
}

// StopBoth leaves monitoring alone when the relay has attached clients.
func StopBoth(ctx context.Context, m *manager.Manager) error {
	state, err := relay.Stop(ctx, m.Root())
	if err != nil {
		return err
	}
	if state.Status != "stopped" {
		return errors.New("relay is still stopping")
	}
	mon, err := monitor.Stop(ctx, m.Root())
	if err != nil {
		return err
	}
	if mon.Status != "stopped" {
		return errors.New("monitor is still stopping")
	}
	return nil
}
