// Package proxymanager provides the manager-facing boundary for proxy tools.
// Persistence and account policy remain owned by internal/manager. This
// package keeps proxy screens and future desktop clients from depending on
// the manager's database implementation.
package proxymanager

import (
	"context"

	core "zss.local/zai/internal/manager"
)

// Backend is the small manager contract needed by a proxy management screen.
// The account manager remains the source of truth for proxy assignments,
// policy, and endpoint health.
type Backend interface {
	ProxyOverview(context.Context) (core.ProxyOverview, error)
	CheckProxy(context.Context, string) (core.ProxyEndpoint, error)
	CheckProxies(context.Context) ([]core.ProxyEndpoint, error)
	Policy() (core.SwitchPolicy, error)
	UpdatePolicyOptions(context.Context, core.PolicyOptions) (core.SwitchPolicy, error)
}

type Service struct{ backend Backend }

func New(backend Backend) Service { return Service{backend: backend} }

func (s Service) Overview(ctx context.Context) (core.ProxyOverview, error) {
	return s.backend.ProxyOverview(ctx)
}

func (s Service) Check(ctx context.Context, name string) (core.ProxyEndpoint, error) {
	return s.backend.CheckProxy(ctx, name)
}

func (s Service) CheckAll(ctx context.Context) ([]core.ProxyEndpoint, error) {
	return s.backend.CheckProxies(ctx)
}

func (s Service) Policy() (core.SwitchPolicy, error) { return s.backend.Policy() }

func (s Service) UpdatePolicy(ctx context.Context, options core.PolicyOptions) (core.SwitchPolicy, error) {
	return s.backend.UpdatePolicyOptions(ctx, options)
}
