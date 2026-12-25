package provider

import (
	"context"
	"errors"
	"net/http"
	"time"
)

var ErrUsageDiscarded = errors.New("profile changed or check expired, discarded usage response")

// LimitReason describes a single HTTP 429. Selection and retry policy use
// the verified quota and relay outcome independently of this explanation.
type LimitReason string

const (
	LimitShort      LimitReason = "short"
	LimitWeekly     LimitReason = "weekly"
	LimitThrottled  LimitReason = "throttled"
	LimitOverloaded LimitReason = "overloaded"
)

// UsageResult contains only structured, displayable provider observations.
// Missing values are unknown. In particular a missing percentage is not zero.
type UsageResult struct {
	Health        string
	HTTPStatus    int
	RetryAt       *time.Time
	LimitReason   LimitReason
	LimitResetAt  *time.Time
	Plan          string
	ResetCredits  *int
	Allowed       *bool
	FamilyAllowed map[string]bool
	Windows       []QuotaWindow
}

type QuotaWindow struct {
	Pool             string     `json:"pool"`
	PoolLabel        string     `json:"pool_label,omitempty"`
	Label            string     `json:"label,omitempty"`
	Window           string     `json:"window"`
	DurationSeconds  int64      `json:"duration_seconds,omitempty"`
	RemainingPercent *float64   `json:"remaining_percent,omitempty"`
	ResetAt          *time.Time `json:"reset_at,omitempty"`
}

// Quota is the most recent successful reading. A later failed check updates
// LiveCheck independently so callers can tell how old the quota is.
type Quota struct {
	ObservedAt    time.Time       `json:"observed_at"`
	Plan          string          `json:"plan,omitempty"`
	ResetCredits  *int            `json:"reset_credits,omitempty"`
	Allowed       *bool           `json:"allowed,omitempty"`
	FamilyAllowed map[string]bool `json:"family_allowed,omitempty"`
	Windows       []QuotaWindow   `json:"windows,omitempty"`
	Selection     SelectionQuota  `json:"selection"`
}

// The adapter chooses which provider windows govern ordinary usage.
type SelectionQuota struct {
	Incomplete bool     `json:"incomplete,omitempty"`
	Exhausted  bool     `json:"exhausted"`
	Remaining  *float64 `json:"remaining_percent,omitempty"`
	// ShortRemaining preserves the short-window ranking balance when
	// Remaining is a combined threshold for multiple windows.
	ShortRemaining  *float64   `json:"short_remaining_percent,omitempty"`
	ResetAt         *time.Time `json:"reset_at,omitempty"`
	WeeklyRemaining *float64   `json:"weekly_remaining_percent,omitempty"`
	WeeklyResetAt   *time.Time `json:"weekly_reset_at,omitempty"`
	ValidUntil      *time.Time `json:"valid_until,omitempty"`
}

type QuotaSelector interface {
	SelectionQuota(UsageResult) SelectionQuota
}

type Usage interface {
	QuotaSelector
	CheckUsage(ctx context.Context, raw []byte) (UsageResult, error)
}

// WeeklyWindowStarter performs the one provider request needed to start an
// otherwise idle usage window. It is deliberately separate from CheckUsage,
// because a quota read cannot start a provider's weekly period.
type WeeklyWindowStarter interface {
	StartWeeklyWindow(ctx context.Context, home string, raw []byte) error
}

// HomeUsage runs a native client against its own profile. The manager
// verifies the identity again after the client may have renewed a token.
type HomeUsage interface {
	QuotaSelector
	CheckHomeUsage(ctx context.Context, home string, expected []byte) (UsageResult, error)
}

type RoutedUsage interface {
	CheckRoutedUsage(context.Context, []byte, http.RoundTripper) (UsageResult, error)
}

type AppServerUsage interface {
	CheckAppServerUsage(context.Context, []byte) (UsageResult, error)
}

// Families names the two routes used by the current switch policy. Opt in
// to weekly deferral only if a primary zero should postpone checks for the
// whole profile. Independent families need regular checks to stay fresh.
type Families struct {
	Primary                string
	Alternate              string
	DeferOnWeeklyDepletion bool
	// Use the adapter's combined family balance for named pool rules.
	// This requires the same windows as direct family selection.
	CombinedPoolLimits bool
}

// QuotaFamilies interprets explicit routes. Other named pools can still
// appear in usage observations and pool policy.
type QuotaFamilies interface {
	Adapter
	SupportsFamilyAuth(mode string) bool
	Families() Families
	FamilyQuota(*Quota, string) (SelectionQuota, bool)
}
