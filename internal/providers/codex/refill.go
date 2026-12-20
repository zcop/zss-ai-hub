//go:build linux || darwin

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"zss.local/zai/internal/manager/provider"
)

var (
	errReadCredits   = errors.New("could not read reset credits, check the profile, connection and Codex version")
	creditIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)
)

type creditResponse struct {
	AccountID             string
	RateLimitResetCredits *struct {
		AvailableCount *int
		Credits        []struct {
			ID, Status, ResetType string
			GrantedAt, ExpiresAt  json.RawMessage
		}
	}
}

// UsageResetCredits always performs a fresh read in the same isolated process
// as any subsequent redemption. The provider may include private freeform
// descriptions, so only validated identifiers and times cross the boundary.
func (a Adapter) UsageResetCredits(ctx context.Context, expected []byte, creditID, key string, authorize func() error) (provider.RefillResult, error) {
	var result provider.RefillResult
	attempted := false
	err := a.withUsageProbe(ctx, expected, func(rpc *daemonRPC, login *credentialDocument, verify func() error) error {
		var response creditResponse
		if rpc.call("account/rateLimits/read", nil, &response) != nil ||
			response.AccountID != "" && response.AccountID != login.workspace {
			return errReadCredits
		}
		var err error
		result, err = response.credits(&login.activeLogin)
		if err != nil || creditID == "" {
			return err
		}
		if authorize == nil || key == "" || !a.availableCredit(result, creditID) {
			return provider.ErrRefillUnavailable
		}
		if err := verify(); err != nil {
			return err
		}
		if err := authorize(); err != nil {
			return err
		}
		params := map[string]string{"creditId": creditID, "idempotencyKey": key}
		var consumed struct{ AccountID, CreditID, Outcome string }
		attempted = true
		if rpc.call("account/rateLimitResetCredit/consume", params, &consumed) != nil ||
			consumed.AccountID != "" && consumed.AccountID != login.workspace ||
			consumed.CreditID != "" && consumed.CreditID != creditID {
			return provider.ErrRefillUnknown
		}
		switch consumed.Outcome {
		case "reset", "alreadyRedeemed":
			result.AvailableCount = nil
		case "nothingToReset":
			// The credit remains available.
		case "noCredit":
			result.AvailableCount = new(int)
		default:
			return provider.ErrRefillUnknown
		}
		result.Outcome, result.CreditID, result.Credits = consumed.Outcome, creditID, nil
		return nil
	})
	if err != nil {
		switch {
		case attempted:
			return provider.RefillResult{}, provider.ErrRefillUnknown
		case errors.Is(err, provider.ErrRefillUnavailable), errors.Is(err, provider.ErrUsageDiscarded):
			return provider.RefillResult{}, err
		default:
			return provider.RefillResult{}, errReadCredits
		}
	}
	return result, nil
}

func (r creditResponse) credits(auth *activeLogin) (provider.RefillResult, error) {
	var result provider.RefillResult
	summary := r.RateLimitResetCredits
	if summary == nil {
		return result, nil
	}
	if summary.AvailableCount == nil || *summary.AvailableCount < 0 {
		return result, errReadCredits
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
			credit.ExpiresAt == nil && len(row.ExpiresAt) > 0 && string(row.ExpiresAt) != "null" {
			return provider.RefillResult{}, errReadCredits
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
