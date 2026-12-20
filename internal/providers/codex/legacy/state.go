// Package legacy imports codex-cli-manager profiles and switching preferences
// into a ZAI catalog. Only the migration command needs this adapter.
package legacy

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"zss.local/zai/internal/manager"
)

// Report identifies migrations from a keyring-configured
// Python manager.
type Report struct {
	manager.ImportReport
	SourceCredentialBackend string `json:"source_credential_backend,omitempty"`
}

// Only the portable fields of codex-cli-manager state are imported.
// Never copy proxy URLs, cached provider replies or a running service state.
type legacyState struct {
	Active   string `json:"active"`
	ActiveID string `json:"active_profile_id"`
	Accounts map[string]*struct {
		Storage        string                     `json:"storage_name"`
		ID             string                     `json:"profile_id"`
		Enabled        *bool                      `json:"enabled"`
		Hold           *time.Time                 `json:"cooldown_until"`
		FamilyHolds    map[string]json.RawMessage `json:"family_cooldowns"`
		RefreshSeconds json.RawMessage            `json:"refresh_policy_seconds"`
	} `json:"accounts"`
	Backend string `json:"credential_backend"`
	Mode    string `json:"switch_mode"`
	Policy  struct {
		Strategy  string             `json:"candidate_strategy"`
		Threshold *float64           `json:"short_threshold_percent"`
		Family    map[string]float64 `json:"family_thresholds"`
		Fallback  string             `json:"family_fallback_strategy"`
		Daemon    string             `json:"daemon_policy"`
		Failures  *int               `json:"refresh_failure_threshold"`
	} `json:"switch_policy"`
	Quota struct {
		Configured bool     `json:"configured"`
		Enabled    *bool    `json:"enabled"`
		Pools      []string `json:"pools"`
		Match      string   `json:"match"`
		Threshold  *float64 `json:"threshold_percent"`
		Age        *int     `json:"max_age_seconds"`
	} `json:"quota_policy"`
}

var legacyName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// Python accepts seconds stored as numbers or integer strings. A missing,
// zero or unreadable preference uses the default without losing the account.
func legacyRefreshSeconds(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return 0
		}
		seconds, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err != nil {
			return 0
		}
		return max(60, seconds)
	}
	var seconds float64
	if json.Unmarshal(raw, &seconds) != nil || seconds == 0 || seconds >= 1<<63 {
		return 0
	}
	return int64(max(60, seconds))
}

func readLegacy(root string) (legacyState, error) {
	var state legacyState
	path := filepath.Join(root, "state.json")
	info, e := os.Lstat(path)
	const limit = 32 << 20
	if e != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return state, errors.New("expected a regular manager state.json up to 32 MiB")
	}
	f, e := os.Open(path)
	if e != nil {
		return state, e
	}
	defer f.Close()
	current, e := f.Stat()
	if e != nil || !os.SameFile(current, info) {
		return state, errors.New("manager state changed while opening")
	}
	raw, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || len(raw) > limit || json.Unmarshal(raw, &state) != nil || len(state.Accounts) == 0 {
		return state, errors.New("invalid or empty manager state")
	}
	switch state.Backend {
	case "", "auto", "file", "keyring":
	default:
		return state, errors.New("unsupported Python manager credential backend")
	}
	return state, nil
}

func (s legacyState) sources(root string) ([]manager.ImportSource, error) {
	var names []string
	// Older monitors sometimes rediscovered the original directory after
	// a rename. Only the explicit mapping owns it if the old row has no ID.
	aliases := map[string]string{}
	for k, v := range s.Accounts {
		if !legacyName.MatchString(k) || v == nil {
			return nil, errors.New("invalid saved profile in manager state")
		}
		if old := s.Accounts[v.Storage]; old != nil && v.Storage != k && old.ID == "" && (old.Storage == "" || old.Storage == v.Storage) {
			aliases[v.Storage] = k
		}
	}
	for k := range s.Accounts {
		if _, alias := aliases[k]; !alias {
			names = append(names, k)
		}
	}
	if name, ok := aliases[s.Active]; ok {
		s.Active = name
	}
	slices.Sort(names)
	var sources []manager.ImportSource
	used := map[string]bool{}
	for _, k := range names {
		a := s.Accounts[k]
		storage := a.Storage
		if storage == "" {
			storage = k
		}
		if !legacyName.MatchString(storage) || used[storage] {
			return nil, errors.New("invalid or duplicate profile directory")
		}
		used[storage] = true
		ref := a.ID
		if ref == "" {
			// Match the stable UUID assigned when Python next saves an
			// older directory, so re-import still finds the existing ID.
			ref = uuid.NewSHA1(uuid.NameSpaceURL, []byte("codex-cli-manager/profile/"+storage)).String()
		}
		active := s.Active == k
		if s.ActiveID != "" {
			active = s.ActiveID == a.ID
		}
		// A keyring-backed live grant can be newer than the working
		// auth.json. Preserve the saved profile unless that file matches
		// it exactly.
		if s.Backend == "keyring" {
			active = false
		}
		familyHolds := make(map[string]time.Time, 2)
		for _, family := range []string{"codex", "review"} {
			var until time.Time
			if raw := a.FamilyHolds[family]; len(raw) > 0 && json.Unmarshal(raw, &until) == nil && !until.IsZero() {
				familyHolds[family] = until
			}
		}
		sources = append(sources, manager.ImportSource{
			RefreshIntervalSeconds: legacyRefreshSeconds(a.RefreshSeconds),
			FamilyHolds:            familyHolds,
			Original:               k, Name: strings.ToLower(strings.ReplaceAll(k, ".", "-")), Reference: root + "\x00" + ref,
			Home: filepath.Join(root, "accounts", storage, ".codex"), WasActive: active, Enabled: a.Enabled == nil || *a.Enabled, Hold: a.Hold,
		})
	}
	return sources, nil
}

func (s legacyState) policy() manager.SwitchPolicy {
	p := manager.DefaultSwitchPolicy()
	if s.Mode != "" {
		p.Mode = s.Mode
	}
	if v := s.Policy.Strategy; v != "" && v != "balanced" && v != "highest-short" {
		p.Strategy = v
	}
	if s.Policy.Threshold != nil {
		p.Threshold = *s.Policy.Threshold
	}
	if v, ok := s.Policy.Family["codex"]; ok {
		p.Threshold = v
	}
	if v, ok := s.Policy.Family["review"]; ok {
		p.AlternateThreshold = v
	}
	if s.Policy.Fallback != "" {
		p.FamilyFallback = s.Policy.Fallback
	}
	if manager.ValidateDaemonPolicy(s.Policy.Daemon) == nil {
		p.DaemonPolicy = s.Policy.Daemon
	}
	if s.Policy.Failures != nil {
		p.FailureThreshold = *s.Policy.Failures
	}
	q := s.Quota
	p.QuotaPaused = q.Enabled != nil && !*q.Enabled
	if q.Configured {
		var pools []string
		for _, v := range q.Pools {
			id := strings.ToLower(strings.TrimSpace(v))
			if id == "code review" {
				id = "review"
			}
			pools = append(pools, strings.ReplaceAll(id, " ", "_"))
		}
		slices.Sort(pools)
		p.Pools = strings.Join(slices.Compact(pools), ",")
		if q.Match != "" {
			p.Match = q.Match
		}
		if q.Threshold != nil {
			p.PoolThreshold = *q.Threshold
		}
		if q.Age != nil {
			p.MaxAgeSeconds = *q.Age
		}
	}
	return p
}
