package manager

import "zss.local/zai/internal/manager/provider"

// Keep the manager's public types available to command, UI and service
// callers. Implementations depend only on the smaller provider package.
type (
	Provider           = provider.Adapter
	Terminal           = provider.Terminal
	CredentialInfo     = provider.CredentialInfo
	CredentialStore    = provider.CredentialStore
	AccountIdentity    = provider.AccountIdentity
	DaemonThreadCounts = provider.DaemonThreadCounts
	DaemonStatus       = provider.DaemonStatus
	LogPosition        = provider.LogPosition
	Model              = provider.Model
	LimitReason        = provider.LimitReason
	UsageResult        = provider.UsageResult
	QuotaWindow        = provider.QuotaWindow
	Quota              = provider.Quota
	SelectionQuota     = provider.SelectionQuota
	RefillCredit       = provider.RefillCredit
	RefillResult       = provider.RefillResult
	RelayLimitKind     = provider.RelayLimitKind
	RelayLimitEvidence = provider.RelayLimitEvidence
	RelayQuotaHeader   = provider.RelayQuotaHeader
)

const (
	LimitShort             = provider.LimitShort
	LimitWeekly            = provider.LimitWeekly
	LimitThrottled         = provider.LimitThrottled
	LimitOverloaded        = provider.LimitOverloaded
	RelayLimitUnclassified = provider.RelayLimitUnclassified
	RelayLimitAmbiguous    = provider.RelayLimitAmbiguous
	RelayLimitExhausted    = provider.RelayLimitExhausted
	RelayLimitCapacity     = provider.RelayLimitCapacity
	RelayQuotaExhausted    = provider.RelayQuotaExhausted
)

var (
	ErrInvalidCredentials = provider.ErrInvalidCredentials
	ErrDaemonBusy         = provider.ErrDaemonBusy
	ErrUsageDiscarded     = provider.ErrUsageDiscarded
	ErrRefillRead         = provider.ErrRefillRead
	ErrRefillUnavailable  = provider.ErrRefillUnavailable
	ErrRefillUnknown      = provider.ErrRefillUnknown
)
