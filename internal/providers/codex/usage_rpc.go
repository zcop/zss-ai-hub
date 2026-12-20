//go:build linux || darwin

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// A disposable, access-only home cannot rotate the saved refresh grant. The
// material used by the probe never includes inactive sessions, API keys or a
// refresh token. Discard the result if the probe changed its login.
func (a Adapter) withUsageProbe(ctx context.Context, raw []byte, call func(*daemonRPC, *credentialDocument, func() error) error) error {
	failed := errors.New("could not verify the isolated Codex usage probe")
	login, err := renewalLogin(raw)
	if err != nil || login.user == "" || login.workspace == "" ||
		login.expiry == nil || !login.expiry.After(time.Now()) || ctx.Err() != nil {
		return errors.New("usage probe requires an unexpired ChatGPT login with a known user and workspace")
	}
	probe := activeLogin{Mode: "chatgpt"}
	probe.Tokens.Access = login.Tokens.Access
	probe.Tokens.ID = login.Tokens.ID
	probe.Tokens.AccountID = login.workspace
	data, err := json.Marshal(map[string]any{"auth_mode": probe.Mode, "tokens": probe.Tokens})
	if err != nil {
		return failed
	}
	tmp, err := os.MkdirTemp("", "zai-usage-*")
	if err != nil {
		return failed
	}
	defer os.RemoveAll(tmp)
	home, err := filepath.EvalSymlinks(tmp)
	if err != nil || configureFileStorage(home) != nil || writePrivate(a.CredentialPath(home), data) != nil {
		return failed
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	verify := func() error {
		if ctx.Err() != nil || !login.expiry.After(time.Now()) ||
			a.verifyRPCTarget(home, data, "chatgpt", login.workspace) != nil {
			return failed
		}
		return nil
	}
	err = withStdioRPC(ctx, home, func(rpc *daemonRPC) error {
		if rpc.initializeWithCapabilities(home, true) != nil || verify() != nil {
			return failed
		}
		return call(rpc, &login, verify)
	})
	if err != nil {
		return err
	}
	return verify()
}

func (a Adapter) appServerUsage(ctx context.Context, raw []byte) provider.UsageResult {
	var result provider.UsageResult
	err := a.withUsageProbe(ctx, raw, func(rpc *daemonRPC, login *credentialDocument, _ func() error) error {
		var reply rateLimitsReply
		if rpc.call("account/rateLimits/read", nil, &reply) != nil || reply.AccountID != "" && reply.AccountID != login.workspace {
			return errDaemonUnknown
		}
		result = reply.usage(login.Tokens.Access, login.Tokens.Refresh, login.Tokens.ID)
		return nil
	})
	if err != nil {
		return provider.UsageResult{}
	}
	return result
}

func (a Adapter) CheckAppServerUsage(ctx context.Context, raw []byte) (provider.UsageResult, error) {
	credentials, err := a.ParseCredentials(raw)
	if err != nil {
		return provider.UsageResult{}, err
	}
	if credentials.Mode != "chatgpt" {
		return provider.UsageResult{Health: "unsupported"}, nil
	}
	if credentials.ExpiresAt != nil && !credentials.ExpiresAt.After(time.Now()) {
		return provider.UsageResult{Health: "auth_required"}, nil
	}
	result := a.appServerUsage(ctx, raw)
	if result.Health == "" {
		result.Health = "invalid_response"
	}
	return result, ctx.Err()
}

type rateLimitsReply struct {
	AccountID             string
	RateLimits            *rpcPool
	RateLimitsByLimitID   map[string]rpcPool
	OrdinaryUsageAllowed  *bool
	RateLimitResetCredits struct{ AvailableCount *int }
}

type rpcPool struct {
	LimitID, PlanType  string
	Primary, Secondary *rpcWindow
	Allowed            *bool
	LimitReached       bool
}

type rpcWindow struct {
	UsedPercent        *float64
	WindowDurationMins int64
	ResetsAt           json.RawMessage
}

func (w *rpcWindow) window() *whamWindow {
	if w == nil || w.WindowDurationMins < 0 || w.WindowDurationMins > math.MaxInt64/60 {
		return nil
	}
	return &whamWindow{Used: w.UsedPercent, Seconds: w.WindowDurationMins * 60, Reset: w.ResetsAt}
}

func (r rateLimitsReply) usage(secrets ...string) provider.UsageResult {
	result := provider.UsageResult{Allowed: r.OrdinaryUsageAllowed}
	if credits := r.RateLimitResetCredits.AvailableCount; credits != nil && *credits >= 0 {
		result.ResetCredits = credits
	}
	pools := r.RateLimitsByLimitID
	if len(pools) == 0 && r.RateLimits != nil {
		id := r.RateLimits.LimitID
		if id == "" {
			id = "codex"
		}
		pools = map[string]rpcPool{id: *r.RateLimits}
	}
	now := time.Now().UTC()
	for _, key := range slices.Sorted(maps.Keys(pools)) {
		pool := pools[key]
		id := usageIdentifier(key, secrets)
		if id == "" || pool.LimitID != "" && canonicalPool(usageIdentifier(pool.LimitID, secrets)) != canonicalPool(id) {
			continue
		}
		if id == "codex" {
			result.Plan = usageIdentifier(pool.PlanType, secrets)
			if pool.LimitReached || pool.Allowed != nil && !*pool.Allowed {
				allowed := false
				result.Allowed = &allowed
			} else if result.Allowed == nil {
				result.Allowed = pool.Allowed
			}
		}
		if canonicalPool(id) == "review" {
			recordReviewAllowance(&result, pool.Allowed, pool.LimitReached)
		}
		limit := whamLimit{Primary: pool.Primary.window(), Secondary: pool.Secondary.window()}
		limit.addWindows(&result, id, now)
	}
	result.Health = usageAvailability(result, r.RateLimits != nil)
	return result
}
