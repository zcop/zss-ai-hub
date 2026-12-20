package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"zss.local/zai/internal/manager/provider"
)

var (
	errRelayRoute   = errors.New("cannot verify the selected ChatGPT workspace")
	errRelayRequest = errors.New("invalid Codex Responses request")
	relayOrigin     = regexp.MustCompile(`^https://((?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*chatgpt\.com)(?::443)?/?$`)
)

func validRelayOrigin(origin, override string) bool {
	match := relayOrigin.FindStringSubmatch(origin)
	return len(match) == 2 && len(match[1]) <= 253 && (override == "NO_CONSTRAINT" || override == "us" || override == "us_cr")
}

// Never use a caller-provided URL or origin override. The manager supplies
// a route established through account/read for the selected workspace.
func (Adapter) RelayRequest(ctx context.Context, grant provider.RelayCredential, path string, raw []byte, headers http.Header) (*http.Request, error) {
	if !validRelayOrigin(grant.Origin, grant.Override) || grant.WorkspaceID == "" || grant.AccessToken == "" {
		return nil, errRelayRoute
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, errRelayRequest
	}
	accept := "text/event-stream"
	switch path {
	case "/v1/responses":
		obj["store"] = json.RawMessage("false")
		obj["stream"] = json.RawMessage("true")
	case "/v1/responses/compact":
		accept = "application/json"
	default:
		return nil, errRelayRequest
	}
	if grant.InstallationID != "" {
		if err := rewriteInstallationMetadata(obj, grant.InstallationID); err != nil {
			return nil, err
		}
	}
	if path == "/v1/responses" || grant.InstallationID != "" {
		var err error
		raw, err = json.Marshal(obj)
		if err != nil {
			return nil, errRelayRequest
		}
	}
	url := strings.TrimSuffix(grant.Origin, "/") + "/backend-api/codex" + strings.TrimPrefix(path, "/v1")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, errRelayRoute
	}
	if err := copyRelayHeaders(req.Header, headers, grant.InstallationID); err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+grant.AccessToken)
	req.Header.Set("ChatGPT-Account-Id", grant.WorkspaceID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Encoding", "identity")
	if req.URL.Hostname() == "gov.chatgpt.com" {
		req.Header.Set("X-OpenAI-Fedramp", "true")
	}
	if grant.Override != "NO_CONSTRAINT" {
		req.Header.Set("X-OpenAI-Account-Routing-Override", grant.Override)
	}
	return req, nil
}

// Only the relay session can validate a turn state against its issuing route.
func (Adapter) RelayTurnStateHeader() string { return "X-Codex-Turn-State" }

// Forward only protocol headers. A verified installation ID applies to turn
// metadata in the header as well as to the Responses body.
func copyRelayHeaders(dst, src http.Header, installationID string) error {
	for _, key := range []string{
		"User-Agent", "Originator", "Version", "OpenAI-Beta", "Session_id", "Session-Id", "Conversation_id", "Thread-Id",
		"X-Codex-Beta-Features", "X-Codex-Turn-Metadata", "X-Codex-Window-Id", "X-Codex-Parent-Thread-Id",
		"X-Codex-Exclude", "X-Codex-Exclude-Stream-Fields", "X-OpenAI-Subagent", "X-Client-Request-Id",
	} {
		if key == "X-Codex-Turn-Metadata" && installationID != "" {
			continue
		}
		if v := src.Get(key); v != "" {
			dst.Set(key, v)
		}
	}
	if installationID != "" {
		return copyInstallationTurnHeader(dst, src, installationID)
	}
	return nil
}
