//go:build linux || darwin

package monitor

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"zss.local/zai/internal/manager"
)

// Only a fixed failure flag is persisted. Provider errors can contain private
// account details. Idle ticks do not imply that a failed check has recovered.
func workerState(root, instance string, failed *bool) (bool, error) {
	control, err := openControl(root, false)
	if err != nil {
		return false, err
	}
	defer control.Close()
	r, err := readRecord(control)
	if err != nil {
		return false, err
	}
	if r.Instance != instance {
		return false, errors.New("usage monitor control record replaced")
	}
	if r.Stopping {
		return false, nil
	}
	if failed != nil && r.Failed != *failed {
		r.Failed = *failed
		if err := publish(control, r); err != nil {
			return false, err
		}
	}
	return true, nil
}

func runChecks(ctx context.Context, root, instance string, refresh Refresh, extra ...Refresh) error {
	return runControlledWorker(ctx, root, instance, func(ctx context.Context) error {
		// Each provider owns its cadence and backoff. Publish one combined
		// warning and drain every in-flight check before releasing the lease.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		checks := append([]Refresh{refresh}, extra...)
		failed := make([]bool, len(checks))
		var mu sync.Mutex
		done := make(chan error, len(checks))
		for i, check := range checks {
			go func() {
				done <- pollProvider(ctx, check, func(status *bool) (bool, error) {
					mu.Lock()
					defer mu.Unlock()
					if status == nil {
						return workerState(root, instance, nil)
					}
					failed[i] = *status
					anyFailed := slices.Contains(failed, true)
					return workerState(root, instance, &anyFailed)
				})
			}()
		}
		var result error
		for range checks {
			result = errors.Join(result, <-done)
			cancel()
		}
		return result
	})
}

func runControlledWorker(ctx context.Context, root, instance string, work func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A stop request must interrupt a slow network check, not just the time
	// between checks. Keep the lease until the worker has actually drained.
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	worker := make(chan error, 1)
	go func() { worker <- work(ctx) }()
	for {
		select {
		case err := <-worker:
			return err
		case <-ctx.Done():
			return <-worker
		case <-poll.C:
			if running, err := workerState(root, instance, nil); err != nil || !running {
				cancel()
				<-worker
				return err
			}
		}
	}
}

func schedule(ctx context.Context, root, instance string, refresh Refresh) error {
	return pollProvider(ctx, refresh, func(status *bool) (bool, error) { return workerState(root, instance, status) })
}
func pollProvider(ctx context.Context, refresh Refresh, state func(*bool) (bool, error)) error {
	workerFailed, profileFailure := false, false
	for {
		if running, err := state(nil); err != nil || !running {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		checked, err := refresh(ctx)
		if ctx.Err() != nil {
			return nil
		}
		aggregate := errors.Is(err, manager.ErrUsageUnhealthy)
		workerError := err != nil && !aggregate
		if checked || workerError {
			workerFailed = workerError
		}
		// A clean aggregate on an idle tick proves that an outstanding
		// profile failure cleared. An idle tick cannot clear a worker error.
		if checked || workerError || profileFailure != aggregate {
			failed := workerFailed || aggregate
			if running, err := state(&failed); err != nil || !running {
				return err
			}
		}
		profileFailure = aggregate
		delay := time.Second
		if workerError && !checked {
			// Manager-level failures have no profile on which to store backoff.
			delay = time.Minute
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
	}
}
