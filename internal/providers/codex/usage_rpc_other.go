//go:build !linux && !darwin

package codex

import (
	"context"

	"zss.local/zai/internal/manager/provider"
)

func (Adapter) appServerUsage(context.Context, []byte) provider.UsageResult {
	return provider.UsageResult{}
}
