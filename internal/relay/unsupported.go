//go:build !linux && !darwin

package relay

import (
	"context"
	"errors"
)

var unsupported = errors.New("the HTTPS relay requires Linux or macOS")

// Native standalone operations remain available on other platforms.
func Running(string) (bool, error)                                  { return false, nil }
func Status(string) (State, error)                                  { return State{}, unsupported }
func Start(context.Context, string, string) (State, error)          { return State{}, unsupported }
func Stop(context.Context, string) (State, error)                   { return State{}, unsupported }
func Run(context.Context, Service, Provider) error                  { return unsupported }
func StartProxy(context.Context, string, string) (State, error)     { return State{}, unsupported }
func StopProxy(context.Context, string) (State, error)              { return State{}, unsupported }
func RunProxy(context.Context, Service, Provider) error             { return unsupported }
func ProxyURL(string) (string, error)                               { return "", unsupported }
func ServeProxyForeground(context.Context, Service, Provider) error { return unsupported }
func WithProxyControl(context.Context, string, func() error) error  { return unsupported }
func PrepareProxy(context.Context, string) (string, error)          { return "", unsupported }
func Launch(context.Context, string, LaunchFunc) error              { return unsupported }
func LaunchTemporary(context.Context, Service, Provider, LaunchFunc) error {
	return unsupported
}
func Check(context.Context, func(context.Context, string) error) error {
	return unsupported
}
