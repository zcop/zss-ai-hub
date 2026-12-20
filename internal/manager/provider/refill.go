package provider

import (
	"context"
	"errors"
	"time"
)

var (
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

type Refill interface {
	SupportsRefillAuth(mode string) bool
	UsageResetCredits(ctx context.Context, expected []byte, creditID, key string, authorize func() error) (RefillResult, error)
}

type RefillEligibility interface {
	RefillCreditAvailable(credit RefillCredit, now time.Time) bool
}
