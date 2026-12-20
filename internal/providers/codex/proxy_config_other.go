//go:build !linux && !darwin

package codex

import (
	"context"
	"errors"
)

var errProxyUnsupported = errors.New("the legacy HTTP proxy requires Linux or macOS")

type ProxyLinkResult struct {
	Linked        bool `json:"linked"`
	WouldChange   bool `json:"would_change"`
	Changed       bool `json:"changed"`
	RestartFailed bool `json:"restart_failed,omitempty"`
}

func (Adapter) CheckLegacyProxy(context.Context) error {
	return errProxyUnsupported
}

func (Adapter) LinkedLegacyProxy(string) (bool, error) {
	return false, errProxyUnsupported
}

func (Adapter) ConfigureLegacyProxy(context.Context, string, string, bool) (ProxyLinkResult, error) {
	return ProxyLinkResult{}, errProxyUnsupported
}
