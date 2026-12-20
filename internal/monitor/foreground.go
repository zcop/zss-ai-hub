package monitor

import (
	"context"
	"errors"
)

var ErrForegroundActive = errors.New("a dashboard owns the usage monitor, move it to the background from F6")

// Foreground owns one monitor for the lifetime of its parent dashboard.
// Stop cancels only this worker and waits until its lease has been released.
type Foreground struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func (f *Foreground) Running() bool {
	if f == nil {
		return false
	}
	select {
	case <-f.done:
		return false
	default:
		return true
	}
}

func (f *Foreground) Stop(ctx context.Context) error {
	if f == nil {
		return nil
	}
	f.cancel()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
