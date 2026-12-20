package worker

import (
	"context"
	"errors"
	"io"
	"time"
)

// Hold the same conversation lease across turns, including idle time, until
// the owner has reaped its worker. Neither workspace nor profile changes the ID.
func acquireLease(root, id string) (io.Closer, error) {
	if !ValidID(id) {
		return nil, errors.New("invalid Antigravity conversation ID")
	}
	return openLease(root, id+".lock", true, ErrConversationBusy)
}

// WithSwitchLock lets turns in different workspaces run together, but
// excludes a profile switch until all turns finish. Acquire this before
// reading the selection and keep it through the last write of the turn.
// An idle worker retains only its conversation lease.
func WithSwitchLock(root string, switchProfile bool, run func() error) error {
	guard, err := openLease(root, "switch.lock", switchProfile, ErrSwitchBusy)
	if err != nil {
		return err
	}
	defer guard.Close()
	return run()
}

// A probe may briefly take the exclusive lock while admitting a check.
// Retry only acquisition, never selection or an already started turn.
func withTurnLock(ctx context.Context, root string, run func() error) error {
	deadline := time.Now().Add(time.Second)
	for {
		guard, err := openLease(root, "switch.lock", false, ErrSwitchBusy)
		if err == nil {
			defer guard.Close()
			return run()
		}
		if !errors.Is(err, ErrSwitchBusy) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
