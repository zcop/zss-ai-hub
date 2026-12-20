//go:build linux || darwin

package monitor

import (
	"context"
	"os"
)

// StartForeground acquires the same per-root lease used by the detached
// process. If another worker owns it, return its status with a nil handle.
func StartForeground(ctx context.Context, root string, refresh Refresh, extra ...Refresh) (*Foreground, State, error) {
	if err := ctx.Err(); err != nil {
		return nil, State{}, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, State{}, err
	}
	lease, r, err := register(root, true, false)
	if err != nil {
		return nil, State{}, err
	}
	if lease == nil {
		state, err := Status(root)
		return nil, state, err
	}
	ctx, cancel := context.WithCancel(ctx)
	f := &Foreground{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(f.done)
		defer lease.Close()
		defer cancel()
		f.err = runChecks(ctx, root, r.Instance, refresh, extra...)
	}()
	return f, r.state(), nil
}
