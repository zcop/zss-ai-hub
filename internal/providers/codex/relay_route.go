//go:build linux || darwin

package codex

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// Cache just the last verified route. Never keep its access/refresh tokens.
// A switch, credential rotation or changed workspace forces a fresh lookup.
var lastRoute struct {
	sync.Mutex
	home             string
	digest           [sha256.Size]byte
	origin, override string
	expires          time.Time
}

func (a Adapter) RelayCredential(ctx context.Context, home string, raw []byte) (provider.RelayCredential, error) {
	login, err := renewalLogin(raw)
	if err != nil || login.user == "" || login.workspace == "" || strings.TrimSpace(login.Tokens.Access) == "" ||
		(login.expiry != nil && !login.expiry.After(time.Now())) {
		return provider.RelayCredential{}, errRelayRoute
	}
	if err := ctx.Err(); err != nil {
		return provider.RelayCredential{}, err
	}
	if err := a.verifyRPCTarget(home, raw, "chatgpt", login.workspace); err != nil {
		return provider.RelayCredential{}, errRelayRoute
	}
	grant := provider.RelayCredential{WorkspaceID: login.workspace, AccessToken: strings.TrimSpace(login.Tokens.Access)}
	if a.legacyProxyURL != "" {
		// Older clients have no workspace routing RPC. The compatibility
		// check rejected clients that require a regional backend origin.
		grant.Origin, grant.Override = "https://chatgpt.com", "NO_CONSTRAINT"
		return grant, nil
	}
	digest := sha256.Sum256(raw)
	lastRoute.Lock()
	if lastRoute.home == home && lastRoute.digest == digest && time.Now().Before(lastRoute.expires) {
		grant.Origin, grant.Override = lastRoute.origin, lastRoute.override
		lastRoute.Unlock()
		return grant, nil
	}
	lastRoute.Unlock()
	err = a.withProfileRPCOptions(ctx, home, raw, "chatgpt", login.workspace, errRelayRoute, true, func(rpc *daemonRPC) error {
		var result struct {
			Account          struct{ Type string }
			UserID           string
			WorkspaceRouting struct{ ChatGPTAccountID, BackendOrigin, AccountRoutingOverride string }
		}
		if rpc.call("account/read", map[string]bool{"refreshToken": false}, &result) != nil ||
			result.Account.Type != "chatgpt" || result.UserID != "" && result.UserID != login.user ||
			result.WorkspaceRouting.ChatGPTAccountID != login.workspace {
			return errRelayRoute
		}
		grant.Origin = result.WorkspaceRouting.BackendOrigin
		grant.Override = result.WorkspaceRouting.AccountRoutingOverride
		if !validRelayOrigin(grant.Origin, grant.Override) {
			return errRelayRoute
		}
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return provider.RelayCredential{}, context.DeadlineExceeded
	}
	if err != nil || a.verifyRPCTarget(home, raw, "chatgpt", login.workspace) != nil {
		return provider.RelayCredential{}, errRelayRoute
	}
	lastRoute.Lock()
	lastRoute.home, lastRoute.digest = home, digest
	lastRoute.origin, lastRoute.override = grant.Origin, grant.Override
	lastRoute.expires = time.Now().Add(5 * time.Minute)
	lastRoute.Unlock()
	return grant, nil
}
