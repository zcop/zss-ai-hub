//go:build !linux && !darwin && !windows

package worker

import (
	"context"
	"errors"
)

func StartACP(context.Context, Config) (Process, error) {
	return nil, errors.New("ACP Antigravity workers are unsupported on this platform")
}
