package codex

import (
	"encoding/json"
	"regexp"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// RefillCreditAvailable applies the same Codex rules to the dashboard preview
// and the fresh provider response checked immediately before redemption.
func (Adapter) RefillCreditAvailable(credit provider.RefillCredit, now time.Time) bool {
	return credit.Status == "available" && credit.ResetType == "codexRateLimits" &&
		(credit.ExpiresAt == nil || credit.ExpiresAt.After(now))
}

var creditIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)

// Both Codex transports use the same checks before exposing credits to
// the manager. Titles, descriptions and other freeform text stay private.
type creditList struct {
	AvailableCount *int
	Credits        []creditEntry
}

type creditEntry struct {
	ID, Status, ResetType string
	GrantedAt, ExpiresAt  json.RawMessage
}

func (summary *creditList) validated(auth *activeLogin) (provider.RefillResult, error) {
	var result provider.RefillResult
	if summary == nil {
		return result, nil
	}
	if summary.AvailableCount == nil || *summary.AvailableCount < 0 {
		return result, provider.ErrRefillRead
	}
	result.AvailableCount = summary.AvailableCount
	seen := make(map[string]bool)
	for _, row := range summary.Credits {
		credit := provider.RefillCredit{
			ID:        auth.displayClaim(row.ID, creditIdentifier),
			Status:    auth.displayClaim(row.Status, creditIdentifier),
			ResetType: auth.displayClaim(row.ResetType, creditIdentifier),
			GrantedAt: creditTime(row.GrantedAt),
			ExpiresAt: creditTime(row.ExpiresAt),
		}
		if credit.ID == "" || credit.Status == "" || credit.ResetType == "" || seen[credit.ID] ||
			credit.GrantedAt == nil && len(row.GrantedAt) > 0 && string(row.GrantedAt) != "null" ||
			credit.ExpiresAt == nil && len(row.ExpiresAt) > 0 && string(row.ExpiresAt) != "null" {
			return provider.RefillResult{}, provider.ErrRefillRead
		}
		seen[credit.ID] = true
		result.Credits = append(result.Credits, credit)
	}
	return result, nil
}

func creditTime(raw json.RawMessage) *time.Time {
	return (whamWindow{Reset: raw}).resetAt(time.Time{})
}

func (a Adapter) availableCredit(result provider.RefillResult, id string) bool {
	if result.AvailableCount == nil || *result.AvailableCount < 1 {
		return false
	}
	for _, credit := range result.Credits {
		if credit.ID == id {
			return a.RefillCreditAvailable(credit, time.Now())
		}
	}
	return false
}

func finishRefill(result *provider.RefillResult, creditID, outcome string) error {
	switch outcome {
	case "reset", "alreadyRedeemed":
		result.AvailableCount = nil
	case "nothingToReset":
		// The credit remains available.
	case "noCredit":
		result.AvailableCount = new(int)
	default:
		return provider.ErrRefillUnknown
	}
	result.Outcome, result.CreditID, result.Credits = outcome, creditID, nil
	return nil
}
