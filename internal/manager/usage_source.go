package manager

import (
	"context"
	"strings"
)

// RefreshSelectedUsage defaults to the selected login. The explicit
// app-server source stays isolated and follows the normal check lease.
func (m *Manager) RefreshSelectedUsage(ctx context.Context, target string, appServer bool) (Profile, error) {
	options := usageOptions{evaluate: true, appServer: appServer}
	if id, byID := strings.CutPrefix(target, "@"); byID {
		return m.usageByID(ctx, id, options)
	}
	if target != "" {
		return m.usageByName(ctx, target, options)
	}
	options.active = true
	p, _, err := m.refresh(ctx, "", "", options)
	return p, err
}
