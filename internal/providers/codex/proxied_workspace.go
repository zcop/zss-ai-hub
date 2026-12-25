//go:build linux || darwin

package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

// Keep this cache separate from native discovery. It stores no credentials
// and a changed login requires a new lookup.
var proxiedWorkspace struct {
	sync.Mutex
	home             string
	digest           [sha256.Size]byte
	origin, override string
	expires          time.Time
}

// Mirror the workspace discovery used by Codex account/read without handing
// the login to a subprocess that may make requests outside the chosen route.
func (a Adapter) RoutedRelayCredential(ctx context.Context, home string, raw []byte, transport http.RoundTripper) (provider.RelayCredential, error) {
	login, err := renewalLogin(raw)
	if err != nil || login.user == "" || login.workspace == "" || strings.TrimSpace(login.Tokens.Access) == "" ||
		(login.expiry != nil && !login.expiry.After(time.Now())) {
		return provider.RelayCredential{}, errRelayRoute
	}
	if err := a.verifyRPCTarget(home, raw, "chatgpt", login.workspace); err != nil {
		return provider.RelayCredential{}, errRelayRoute
	}
	grant := provider.RelayCredential{WorkspaceID: login.workspace, AccessToken: strings.TrimSpace(login.Tokens.Access)}
	digest := sha256.Sum256(raw)
	proxiedWorkspace.Lock()
	if proxiedWorkspace.home == home && proxiedWorkspace.digest == digest && time.Now().Before(proxiedWorkspace.expires) {
		grant.Origin, grant.Override = proxiedWorkspace.origin, proxiedWorkspace.override
		proxiedWorkspace.Unlock()
		return grant, nil
	}
	proxiedWorkspace.Unlock()
	origin := chatGPTOrigin(raw)
	grant.Origin, grant.Override, err = discoverProxiedWorkspace(ctx, origin, grant, transport)
	if err != nil {
		return provider.RelayCredential{}, err
	}
	if a.verifyRPCTarget(home, raw, "chatgpt", login.workspace) != nil {
		return provider.RelayCredential{}, errRelayRoute
	}
	proxiedWorkspace.Lock()
	proxiedWorkspace.home, proxiedWorkspace.digest = home, digest
	proxiedWorkspace.origin, proxiedWorkspace.override = grant.Origin, grant.Override
	proxiedWorkspace.expires = time.Now().Add(5 * time.Minute)
	proxiedWorkspace.Unlock()
	return grant, nil
}

func discoverProxiedWorkspace(ctx context.Context, origin string, grant provider.RelayCredential, transport http.RoundTripper) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/backend-api/wham/accounts/check", nil)
	if err != nil {
		return "", "", errRelayRoute
	}
	req.Header.Set("Authorization", "Bearer "+grant.AccessToken)
	req.Header.Set("ChatGPT-Account-Id", grant.WorkspaceID)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "zai")
	if origin == govChatGPTOrigin {
		req.Header.Set("X-OpenAI-Fedramp", "true")
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", errRelayRoute
	}
	const maxAccountsBody = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAccountsBody+1))
	if err != nil {
		return "", "", proxy.ErrUpstreamUnavailable
	}
	if len(data) > maxAccountsBody {
		return "", "", errRelayRoute
	}
	return selectProxiedWorkspace(data, grant.WorkspaceID, origin)
}

type workspaceEntry struct {
	ID          string `json:"id"`
	AccountID   string `json:"account_id"`
	Origin      string `json:"workspace_backend_origin"`
	Override    string `json:"account_routing_override"`
	Deactivated bool   `json:"is_deactivated"`
}

func selectProxiedWorkspace(data []byte, workspaceID, discoveryOrigin string) (string, string, error) {
	var reply struct {
		Accounts json.RawMessage `json:"accounts"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return "", "", errRelayRoute
	}
	var accounts []workspaceEntry
	if json.Unmarshal(reply.Accounts, &accounts) != nil {
		// Older account inventories are keyed by workspace ID. The
		// special default alias must not count as a second workspace.
		var byID map[string]struct{ Account workspaceEntry }
		if json.Unmarshal(reply.Accounts, &byID) != nil {
			return "", "", errRelayRoute
		}
		entry := byID[workspaceID].Account
		if workspaceID == "default" || entry.AccountID != workspaceID {
			return "", "", errRelayRoute
		}
		entry.ID = entry.AccountID
		accounts = []workspaceEntry{entry}
	}
	var selected workspaceEntry
	for _, entry := range accounts {
		if entry.ID == workspaceID {
			if selected.ID != "" || entry.Deactivated {
				return "", "", errRelayRoute
			}
			selected = entry
		}
	}
	if selected.ID == "" {
		return "", "", errRelayRoute
	}
	origin := selected.Origin
	if origin == "NO_CONSTRAINT" && discoveryOrigin != govChatGPTOrigin {
		origin = defaultChatGPTOrigin
	}
	if !validRelayOrigin(origin, selected.Override) ||
		discoveryOrigin == govChatGPTOrigin && strings.TrimSuffix(origin, "/") != govChatGPTOrigin {
		return "", "", errRelayRoute
	}
	return origin, selected.Override, nil
}
