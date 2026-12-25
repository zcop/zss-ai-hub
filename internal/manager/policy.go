package manager

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
)

const (
	ProxyFailoverStrict  = "strict"
	ProxyFailoverProfile = "profile"
	ProxyFallbackKill    = "kill-switch"
	ProxyFallbackDirect  = "direct"
)

// Automatic selection is opt-in. A running relay uses a new selection on
// the next request. A direct client may cache its previous login.
type SwitchPolicy struct {
	Mode               string  `json:"mode"`
	Strategy           string  `json:"strategy"`
	Threshold          float64 `json:"threshold_percent"`
	AlternateThreshold float64 `json:"alternate_threshold_percent"`
	FamilyFallback     string  `json:"family_fallback"`
	ProxyFailover      string  `json:"proxy_failover"`
	ProxyFallback      string  `json:"proxy_fallback"`
	DaemonPolicy       string  `json:"daemon_policy"`
	FailureThreshold   int     `json:"failure_threshold"`
	InvalidAuth        bool    `json:"invalid_auth"`
	QuotaPaused        bool    `json:"quota_paused"`
	Pools              string  `json:"pools,omitempty"`
	Match              string  `json:"match"`
	PoolThreshold      float64 `json:"pool_threshold_percent"`
	MaxAgeSeconds      int     `json:"max_age_seconds"`
}

// PolicyOptions is a partial update. Zero and false are meaningful values.
// Supply an empty Pools slice to return to ordinary quota selection.
type PolicyOptions struct {
	Mode, Strategy     string
	Threshold          *float64
	AlternateThreshold *float64
	FamilyFallback     string
	ProxyFailover      string
	ProxyFallback      string
	DaemonPolicy       string
	FailureThreshold   *int
	InvalidAuth        *bool
	QuotaPaused        *bool
	Pools              *[]string
	Match              string
	PoolThreshold      *float64
	MaxAgeSeconds      *int
}

var policyPoolName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (p SwitchPolicy) validate() error {
	if p.Mode != "manual" && p.Mode != "auto" {
		return errors.New("mode must be manual or auto")
	}
	switch p.Strategy {
	case "flat", "smart", "round-robin":
	default:
		return errors.New("strategy must be flat, smart or round-robin")
	}
	if p.Threshold < 0 || p.Threshold > 100 || math.IsNaN(p.Threshold) {
		return errors.New("threshold must be a percentage from 0 to 100")
	}
	if p.AlternateThreshold < 0 || p.AlternateThreshold > 100 || math.IsNaN(p.AlternateThreshold) {
		return errors.New("alternate family threshold must be a percentage from 0 to 100")
	}
	if !ValidFamilyFallback(p.FamilyFallback) {
		return errFamilyFallback
	}
	if p.ProxyFailover != ProxyFailoverStrict && p.ProxyFailover != ProxyFailoverProfile {
		return errors.New("proxy failover must be strict or profile")
	}
	if p.ProxyFallback != ProxyFallbackKill && p.ProxyFallback != ProxyFallbackDirect {
		return errors.New("proxy fallback must be kill-switch or direct")
	}
	if err := ValidateDaemonPolicy(p.DaemonPolicy); err != nil {
		return err
	}
	if p.FailureThreshold < 0 {
		return errors.New("failure threshold must be zero or a positive number of checks")
	}
	if p.Match != "any" && p.Match != "all" {
		return errors.New("pool match must be any or all")
	}
	if p.PoolThreshold < 0 || p.PoolThreshold > 100 || math.IsNaN(p.PoolThreshold) {
		return errors.New("pool threshold must be a percentage from 0 to 100")
	}
	if p.MaxAgeSeconds < 1 || p.MaxAgeSeconds > 86400 {
		return errors.New("pool maximum age must be from 1 to 86400 seconds")
	}
	if p.Pools != "" {
		for name := range strings.SplitSeq(p.Pools, ",") {
			if !policyPoolName.MatchString(name) {
				return errors.New("invalid quota pool identifier")
			}
		}
	}
	return nil
}

func (m *Manager) readPolicy(q rowQuerier) (SwitchPolicy, error) {
	return providerPolicy(q, m.provider.ID())
}

// DefaultSwitchPolicy is also the starting point for imported settings.
func DefaultSwitchPolicy() SwitchPolicy {
	return SwitchPolicy{
		Mode: "manual", Strategy: "flat", Threshold: 10, AlternateThreshold: 10,
		FamilyFallback: "same-family-first", DaemonPolicy: DaemonGraceful, ProxyFailover: ProxyFailoverStrict,
		ProxyFallback: ProxyFallbackKill,
		Match:         "any", PoolThreshold: 10, MaxAgeSeconds: 1800,
	}
}

func providerPolicy(q rowQuerier, provider string) (SwitchPolicy, error) {
	p := DefaultSwitchPolicy()
	var data string
	err := q.QueryRow("SELECT value FROM settings WHERE key=?", provider+".switch_policy").Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return SwitchPolicy{}, err
	}
	// Older ZAI policies applied the same threshold to both families.
	// Preserve that starting value without confusing an explicit zero with
	// an absent field. JSON cannot encode NaN.
	p.AlternateThreshold = math.NaN()
	if json.Unmarshal([]byte(data), &p) != nil {
		return SwitchPolicy{}, errors.New("invalid switch policy in catalog")
	}
	if math.IsNaN(p.AlternateThreshold) {
		p.AlternateThreshold = p.Threshold
	}
	return p, p.validate()
}

func (m *Manager) Policy() (SwitchPolicy, error) { return m.readPolicy(m.db) }

// UpdatePolicy changes only the supplied fields under the catalog writer lock.
func (m *Manager) UpdatePolicy(ctx context.Context, mode, strategy string, threshold *float64) (SwitchPolicy, error) {
	return m.UpdatePolicyOptions(ctx, PolicyOptions{Mode: mode, Strategy: strategy, Threshold: threshold})
}

func (m *Manager) UpdatePolicyOptions(ctx context.Context, options PolicyOptions) (SwitchPolicy, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return SwitchPolicy{}, err
	}
	defer tx.Rollback()
	p, err := m.readPolicy(tx)
	if err != nil {
		return SwitchPolicy{}, err
	}
	previous := p
	if options.Mode != "" {
		p.Mode = options.Mode
	}
	if options.Strategy != "" {
		p.Strategy = options.Strategy
	}
	if options.Threshold != nil {
		p.Threshold = *options.Threshold
	}
	if options.AlternateThreshold != nil {
		p.AlternateThreshold = *options.AlternateThreshold
	}
	if options.FamilyFallback != "" {
		p.FamilyFallback = options.FamilyFallback
	}
	if options.ProxyFailover != "" {
		p.ProxyFailover = options.ProxyFailover
	}
	if options.ProxyFallback != "" {
		p.ProxyFallback = options.ProxyFallback
	}
	if options.DaemonPolicy != "" {
		p.DaemonPolicy = options.DaemonPolicy
	}
	if options.FailureThreshold != nil {
		p.FailureThreshold = *options.FailureThreshold
	}
	if options.InvalidAuth != nil {
		p.InvalidAuth = *options.InvalidAuth
	}
	if options.QuotaPaused != nil {
		p.QuotaPaused = *options.QuotaPaused
	}
	if options.Match != "" {
		p.Match = options.Match
	}
	if options.PoolThreshold != nil {
		p.PoolThreshold = *options.PoolThreshold
	}
	if options.MaxAgeSeconds != nil {
		p.MaxAgeSeconds = *options.MaxAgeSeconds
	}
	if options.Pools != nil {
		names := slices.Clone(*options.Pools)
		for _, name := range names {
			if !policyPoolName.MatchString(name) {
				return SwitchPolicy{}, errors.New("invalid quota pool identifier")
			}
		}
		slices.Sort(names)
		p.Pools = strings.Join(slices.Compact(names), ",")
	}
	// A single AGY threshold edit must affect the rule currently in use.
	// An explicit pool threshold always takes precedence.
	if p.Pools != "" && options.PoolThreshold == nil {
		f := quotaFamilies(m.provider)
		if f.CombinedPoolLimits {
			switch {
			case p.Pools == f.Alternate && options.AlternateThreshold != nil:
				p.PoolThreshold = p.AlternateThreshold
			case options.Threshold != nil:
				p.PoolThreshold = p.Threshold
			}
		}
	}
	if err := p.validate(); err != nil {
		return SwitchPolicy{}, err
	}
	if err := m.savePolicy(tx, previous, p); err != nil {
		return SwitchPolicy{}, err
	}
	return p, tx.Commit()
}

func (m *Manager) savePolicy(tx *sql.Tx, previous, p SwitchPolicy) error {
	if p.Pools != previous.Pools && p.Pools != "" {
		f := quotaFamilies(m.provider)
		if f.CombinedPoolLimits && p.includesPool(f.Primary) != p.includesPool(f.Alternate) {
			family := f.Primary
			if p.includesPool(f.Alternate) {
				family = f.Alternate
			}
			if err := saveWorkerFamily(tx, m.provider.ID(), family); err != nil {
				return err
			}
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", m.provider.ID()+".switch_policy", string(raw)); err != nil {
		return err
	}
	if !p.QuotaPaused && p.Pools != "" && (previous.QuotaPaused || p.Pools != previous.Pools || p.MaxAgeSeconds != previous.MaxAgeSeconds) {
		return m.reschedulePools(tx, p)
	}
	return nil
}
