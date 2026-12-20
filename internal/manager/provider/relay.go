package provider

import (
	"context"
	"net/http"
	"time"
)

// RelayCredential is transient. Policy, catalog identifiers, credential
// digests and proxy bindings stay with the manager.
type RelayCredential struct {
	InstallationID string `json:"-"`
	AccessToken    string `json:"-"`
	WorkspaceID    string `json:"-"`
	Origin         string `json:"-"`
	Override       string `json:"-"`
}

func (RelayCredential) String() string   { return "[private relay credential]" }
func (RelayCredential) GoString() string { return "[private relay credential]" }

type Relay interface {
	SupportsRelayAuth(mode string) bool
	RelayCredential(context.Context, string, []byte) (RelayCredential, error)
}

type RoutedRelay interface {
	RoutedRelayCredential(context.Context, string, []byte, http.RoundTripper) (RelayCredential, error)
}

type RelayLimitKind uint8

const (
	RelayLimitUnclassified RelayLimitKind = iota
	RelayLimitAmbiguous
	RelayLimitExhausted
	RelayLimitCapacity
)

// RelayQuotaExhausted records provider-confirmed exhaustion. Ordinary HTTP
// 429 responses and generic stream throttles remain rate_limited.
const RelayQuotaExhausted = "quota_exhausted"

// RelayLimitEvidence separates the provider's decision from the small set
// of diagnostic measurements. These headers are not a live usage reading.
type RelayLimitEvidence struct {
	Kind      RelayLimitKind    `json:"-"`
	ByHeader  bool              `json:"-"`
	Reason    LimitReason       `json:"-"`
	ResetAt   *time.Time        `json:"-"`
	Code      string            `json:"backend_code,omitempty"`
	Primary   *RelayQuotaHeader `json:"primary,omitempty"`
	Secondary *RelayQuotaHeader `json:"secondary,omitempty"`
}

type RelayQuotaHeader struct {
	UsedPercent       *float64   `json:"used_percent,omitempty"`
	WindowMinutes     *float64   `json:"window_minutes,omitempty"`
	ResetAfterSeconds *float64   `json:"reset_after_seconds,omitempty"`
	ResetAt           *time.Time `json:"reset_at,omitempty"`
}
