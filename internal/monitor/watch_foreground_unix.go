//go:build linux || darwin

package monitor

import (
	"context"
	"errors"
	"time"
)

// RunWatch has the same operator stop and lease rules as the usage monitor.
// The foreground loop polls logs without also running the quota scheduler.
func RunWatch(ctx context.Context, root string, interval time.Duration, once bool, poll func(context.Context) error) error {
	lease, state, err := register(root, true, true)
	if err != nil {
		return err
	}
	if lease == nil {
		return errors.New("a monitor already owns this catalog")
	}
	defer lease.Close()
	return runControlledWorker(ctx, root, state.Instance, func(ctx context.Context) error {
		for {
			if ctx.Err() != nil {
				return nil
			}
			if err := poll(ctx); err != nil || once {
				return err
			}
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
	})
}
