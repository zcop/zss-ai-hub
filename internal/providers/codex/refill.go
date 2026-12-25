//go:build linux || darwin

package codex

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager/provider"
)

// UsageResetCredits always performs a fresh read in the same isolated process
// as any subsequent redemption. The provider may include private freeform
// descriptions, so only validated identifiers and times cross the boundary.
func (a Adapter) UsageResetCredits(ctx context.Context, expected []byte, creditID, key string, authorize func() error) (provider.RefillResult, error) {
	var result provider.RefillResult
	var authorizationErr error
	attempted := false
	err := a.withUsageProbe(ctx, expected, func(rpc *daemonRPC, login *credentialDocument, verify func() error) error {
		var response struct {
			AccountID             string
			RateLimitResetCredits *creditList
		}
		if rpc.call("account/rateLimits/read", nil, &response) != nil ||
			response.AccountID != "" && response.AccountID != login.workspace {
			return provider.ErrRefillRead
		}
		var err error
		result, err = response.RateLimitResetCredits.validated(&login.activeLogin)
		if err != nil || creditID == "" {
			return err
		}
		if authorize == nil || key == "" || !a.availableCredit(result, creditID) {
			return provider.ErrRefillUnavailable
		}
		if err := verify(); err != nil {
			return err
		}
		if authorizationErr = authorize(); authorizationErr != nil {
			return authorizationErr
		}
		params := map[string]string{"creditId": creditID, "idempotencyKey": key}
		var consumed struct{ AccountID, CreditID, Outcome string }
		attempted = true
		if rpc.call("account/rateLimitResetCredit/consume", params, &consumed) != nil ||
			consumed.AccountID != "" && consumed.AccountID != login.workspace ||
			consumed.CreditID != "" && consumed.CreditID != creditID {
			return provider.ErrRefillUnknown
		}
		return finishRefill(&result, creditID, consumed.Outcome)
	})
	if err != nil {
		switch {
		case attempted:
			return provider.RefillResult{}, provider.ErrRefillUnknown
		case authorizationErr != nil:
			return provider.RefillResult{}, authorizationErr
		case errors.Is(err, provider.ErrRefillUnavailable), errors.Is(err, provider.ErrUsageDiscarded):
			return provider.RefillResult{}, err
		default:
			return provider.RefillResult{}, provider.ErrRefillRead
		}
	}
	return result, nil
}
