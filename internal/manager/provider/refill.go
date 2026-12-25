package provider

import (
	"context"
	"errors"
	"net/http"
	"time"
)

var (
	ErrRefillRead        = errors.New("could not read reset credits, check the profile and connection")
	ErrRefillUnavailable = errors.New("credit unavailable or expired, check the profile's current refill credits")
	ErrRefillUnknown     = errors.New("reset outcome unknown, check refill credits before retrying the same credit ID")
)

type RefillCredit struct {
	ID        string     `json:"id"`
	Status    string     `json:"status"`
	ResetType string     `json:"reset_type"`
	GrantedAt *time.Time `json:"granted_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type RefillResult struct {
	Name           string         `json:"profile"`
	ProfileID      string         `json:"profile_id"`
	AvailableCount *int           `json:"available_count"`
	Credits        []RefillCredit `json:"credits,omitempty"`
	CreditID       string         `json:"credit_id,omitempty"`
	Outcome        string         `json:"outcome,omitempty"`
	QuotaRefreshed bool           `json:"quota_refreshed"`
}

type RefillAuth interface {
	SupportsRefillAuth(mode string) bool
}

type Refill interface {
	RefillAuth
	UsageResetCredits(ctx context.Context, expected []byte, creditID, key string, authorize func() error) (RefillResult, error)
}

// RoutedRefill uses only the supplied transport for the credit check and
// redemption. Call authorize immediately before spending a verified credit.
// Return ErrRefillUnknown if a redemption might have reached the provider.
type RoutedRefill interface {
	RefillAuth
	UsageResetCreditsRouted(ctx context.Context, expected []byte, creditID, key string, authorize func() error, transport http.RoundTripper) (RefillResult, error)
}

type RefillEligibility interface {
	RefillCreditAvailable(credit RefillCredit, now time.Time) bool
}
