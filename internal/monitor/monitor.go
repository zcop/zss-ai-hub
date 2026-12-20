// Package monitor schedules manager usage checks independently of UI redraws.
package monitor

import "context"

// ChildCommand is an internal entry point of the same executable, gated by
// a startup pipe inherited from Start.
const ChildCommand = "--run-monitor"

// State reflects a live monitor lease. PID is informational, never a stop target.
type State struct {
	Status     string `json:"status"`
	PID        int    `json:"pid,omitempty"`
	Watch      bool   `json:"watch,omitempty"`
	Foreground bool   `json:"foreground,omitempty"`
	LastError  string `json:"last_error,omitempty"`
}

// Refresh processes at most one due profile. The manager owns all provider
// policies, per-profile retry times, observations and credential handling.
type Refresh func(context.Context) (bool, error)
