//go:build !linux && !darwin

package monitor

import (
	"context"
	"errors"
	"time"
)

func RunWatch(context.Context, string, time.Duration, bool, func(context.Context) error) error {
	return errors.New("Codex log watching requires Linux or macOS")
}
