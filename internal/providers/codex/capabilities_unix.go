//go:build linux || darwin

package codex

import "zss.local/zai/internal/manager/provider"

var (
	_ provider.Activation             = Adapter{}
	_ provider.Renewal                = Adapter{}
	_ provider.SessionRefresher       = Adapter{}
	_ provider.ForcedSwitch           = Adapter{}
	_ provider.DaemonState            = Adapter{}
	_ provider.DaemonController       = Adapter{}
	_ provider.ForcedDaemonController = Adapter{}
	_ provider.DaemonThreads          = Adapter{}
	_ provider.AppServerUsage         = Adapter{}
	_ provider.Models                 = Adapter{}
	_ provider.ModelCache             = Adapter{}
	_ provider.Refill                 = Adapter{}
	_ provider.RefillEligibility      = Adapter{}
	_ provider.Relay                  = Adapter{}
	_ provider.RoutedRelay            = Adapter{}
)
