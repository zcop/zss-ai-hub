//go:build !linux && !darwin

package codex

import "zss.local/zai/internal/manager/provider"

// Detached monitors are explicitly unsupported on these platforms.
type QuotaLogWatch struct{}

func (*QuotaLogWatch) Poll(string) bool                  { return false }
func (*QuotaLogWatch) Reset()                            {}
func (*QuotaLogWatch) Load([]provider.LogPosition)       {}
func (*QuotaLogWatch) Positions() []provider.LogPosition { return nil }
