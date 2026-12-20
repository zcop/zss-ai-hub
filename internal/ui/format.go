// Package ui shares presentation helpers across the command line and dashboard.
package ui

import (
	"fmt"
	"time"
)

// CheckInterval displays only units accepted by the interval editor.
func CheckInterval(interval time.Duration) string {
	if interval%time.Hour == 0 {
		return fmt.Sprintf("%dh", interval/time.Hour)
	}
	return WindowDuration(int64(interval / time.Second))
}

// WindowDuration uses the largest exact unit and leaves unknown durations blank.
func WindowDuration(seconds int64) string {
	switch {
	case seconds <= 0:
		return ""
	case seconds%86400 == 0:
		return fmt.Sprintf("%dd", seconds/86400)
	case seconds%3600 == 0:
		return fmt.Sprintf("%dh", seconds/3600)
	case seconds%60 == 0:
		return fmt.Sprintf("%dm", seconds/60)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}
