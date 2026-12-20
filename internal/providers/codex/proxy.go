package codex

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"

	"zss.local/zai/internal/manager/provider"
)

var legacyProxyPattern = regexp.MustCompile(`^http://127\.0\.0\.1:43180/[A-Z2-7]{52}/backend-api$`)
var clientVersionPattern = regexp.MustCompile(`^[a-zA-Z0-9.+_-]{1,64}$`)

// LegacyProxyAdapter is used only by a compatibility-checked local worker.
func LegacyProxyAdapter(endpoint string) (Adapter, error) {
	if !legacyProxyPattern.MatchString(endpoint) {
		return Adapter{}, errRelayRoute
	}
	return Adapter{legacyProxyURL: endpoint}, nil
}

func (a Adapter) ProxyRequest(ctx context.Context, grant provider.RelayCredential, method, path, query string, raw []byte, headers http.Header) (*http.Request, error) {
	if grant.Origin != "https://chatgpt.com" || grant.Override != "NO_CONSTRAINT" || grant.WorkspaceID == "" || grant.AccessToken == "" {
		return nil, errRelayRoute
	}
	accept := "application/json"
	switch path {
	case "/backend-api/codex/responses", "/backend-api/codex/responses/compact":
		if method != http.MethodPost || query != "" {
			return nil, errRelayRequest
		}
		return a.RelayRequest(ctx, grant, "/v1"+path[len("/backend-api/codex"):], raw, headers)
	case "/backend-api/codex/models":
		values, err := url.ParseQuery(query)
		if values.Has("client_version") {
			version := values["client_version"]
			if len(version) != 1 || !clientVersionPattern.MatchString(version[0]) {
				return nil, errRelayRequest
			}
			delete(values, "client_version")
			query = "client_version=" + url.QueryEscape(version[0])
		} else {
			query = ""
		}
		if err != nil || len(values) != 0 {
			return nil, errRelayRequest
		}
	case "/backend-api/wham/usage":
		if query != "" {
			return nil, errRelayRequest
		}
	default:
		return nil, errRelayRequest
	}
	if (method != http.MethodGet && method != http.MethodHead) || len(raw) != 0 {
		return nil, errRelayRequest
	}
	target := url.URL{Scheme: "https", Host: "chatgpt.com", Path: path, RawQuery: query}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, errRelayRequest
	}
	if err := copyRelayHeaders(req.Header, headers, grant.InstallationID); err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Authorization", "Bearer "+grant.AccessToken)
	req.Header.Set("ChatGPT-Account-Id", grant.WorkspaceID)
	return req, nil
}
