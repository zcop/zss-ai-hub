//go:build !linux && !darwin && !windows

package worker

import (
	"errors"
	"io"
)

func openLease(string, string, bool, error) (io.Closer, error) {
	return nil, errors.New("Antigravity worker locks are unsupported on this platform")
}
