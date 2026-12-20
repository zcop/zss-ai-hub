//go:build !linux && !darwin

package monitor

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("usage monitoring currently requires Linux or macOS")

func Start(context.Context, string, ...string) (State, error)      { return State{}, errUnsupported }
func Stop(context.Context, string) (State, error)                  { return State{}, errUnsupported }
func StopBackground(context.Context, string, State) (State, error) { return State{}, errUnsupported }
func Status(string) (State, error)                                 { return State{}, errUnsupported }
func Run(context.Context, string, Refresh, ...Refresh) error       { return errUnsupported }
func StartForeground(context.Context, string, Refresh, ...Refresh) (*Foreground, State, error) {
	return nil, State{}, errUnsupported
}
