//go:build !linux && !darwin && !windows

package worker

import (
	"context"
	"errors"
)

func StartNative(context.Context, Config) (Process, error) {
	return nil, errors.New("native Antigravity workers are unsupported on this platform")
}
