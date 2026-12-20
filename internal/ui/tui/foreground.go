package tui

import (
	"context"
	"errors"
	"sync"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/services"
)

// The dashboard owns this lifetime across terminal redraws and sign-in
// prompts. Only service operations replace the handle.
type foregroundControl struct {
	agy      *manager.Manager
	lifetime context.Context
	mu       sync.Mutex
	worker   *monitor.Foreground
}

func (f *foregroundControl) current() *monitor.Foreground {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.worker
}

func (f *foregroundControl) running() bool { return f.current().Running() }

func (f *foregroundControl) start(ctx context.Context, m *manager.Manager) (monitor.State, error) {
	if err := ctx.Err(); err != nil {
		return monitor.State{}, err
	}
	var extra []monitor.Refresh
	if f.agy != nil {
		extra = append(extra, f.agy.MonitorRefresh)
	}
	worker, state, err := monitor.StartForeground(f.lifetime, m.Root(), m.MonitorRefresh, extra...)
	if worker != nil {
		f.mu.Lock()
		f.worker = worker
		f.mu.Unlock()
	}
	return state, err
}

// Drain the current check before the detached worker can acquire the lease.
// If startup fails, resume foreground checks if the lease is still free.
func (f *foregroundControl) handoff(ctx context.Context, m *manager.Manager, launch func() (services.State, error)) (services.State, error) {
	worker := f.current()
	if !worker.Running() {
		return launch()
	}
	if err := worker.Stop(ctx); err != nil {
		return services.State{}, err
	}
	state, err := launch()
	if err != nil && ctx.Err() == nil {
		var restoreErr error
		state.Monitor, restoreErr = f.start(ctx, m)
		err = errors.Join(err, restoreErr)
	}
	return state, err
}

func (u *serviceUpdate) detachAndClose(ctx context.Context, m *manager.Manager, f *foregroundControl) string {
	if !f.running() {
		return "This dashboard no longer owns the usage monitor."
	}
	home, err := m.DefaultHome()
	if err != nil {
		return "Could not locate the working home. Foreground checks continue."
	}
	u.state, err = f.handoff(ctx, m, func() (services.State, error) {
		state, err := monitor.Start(ctx, m.Root(), "CODEX_HOME="+home)
		if err == nil && state.Status != "running" {
			err = errors.New("usage monitor did not enter background")
		}
		return services.State{Monitor: state}, err
	})
	if err != nil {
		return f.startFailureMessage("Could not move the monitor. Press 2 for status.")
	}
	u.close = true
	return "Usage monitor running in the background."
}

func (f *foregroundControl) startFailureMessage(fallback string) string {
	if f.running() {
		return "Background start failed. Foreground monitoring resumed."
	}
	return fallback
}
