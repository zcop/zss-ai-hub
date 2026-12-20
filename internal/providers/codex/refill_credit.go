package codex

import (
	"time"

	"zss.local/zai/internal/manager/provider"
)

// RefillCreditAvailable applies the same Codex rules to the dashboard preview
// and the fresh provider response checked immediately before redemption.
func (Adapter) RefillCreditAvailable(credit provider.RefillCredit, now time.Time) bool {
	return credit.Status == "available" && credit.ResetType == "codexRateLimits" &&
		(credit.ExpiresAt == nil || credit.ExpiresAt.After(now))
}
