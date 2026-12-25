package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

// A native probe cannot enforce a profile's proxy. Use the same WHAM
// endpoints as Codex, with one pinned transport for both operations.
func (a Adapter) UsageResetCreditsRouted(ctx context.Context, expected []byte, creditID, key string, authorize func() error, transport http.RoundTripper) (provider.RefillResult, error) {
	if transport == nil {
		return provider.RefillResult{}, proxy.ErrInvalidRoute
	}
	login, err := renewalLogin(expected)
	if err != nil || login.user == "" || login.workspace == "" || login.expiry == nil || !login.expiry.After(time.Now()) {
		return provider.RefillResult{}, provider.ErrRefillRead
	}
	endpoint := chatGPTOrigin(expected) + "/backend-api/wham/rate-limit-reset-credits"
	var list whamCredits
	if err := creditRequest(ctx, transport, &login, endpoint, nil, nil, &list); err != nil {
		return provider.RefillResult{}, err
	}
	result, err := list.validated(&login)
	if err != nil || creditID == "" {
		return result, err
	}
	if authorize == nil || key == "" || !a.availableCredit(result, creditID) {
		return provider.RefillResult{}, provider.ErrRefillUnavailable
	}

	body, err := json.Marshal(map[string]string{"redeem_request_id": key, "credit_id": creditID})
	if err != nil {
		return provider.RefillResult{}, provider.ErrRefillRead
	}
	var reply struct {
		Code      string
		AccountID string          `json:"account_id"`
		CreditID  string          `json:"credit_id"`
		RequestID string          `json:"redeem_request_id"`
		Windows   json.RawMessage `json:"windows_reset"`
		Error     json.RawMessage
	}
	if err := creditRequest(ctx, transport, &login, endpoint+"/consume", body, authorize, &reply); err != nil {
		return provider.RefillResult{}, err
	}
	var windows int64
	if reply.AccountID != "" && reply.AccountID != login.workspace ||
		reply.CreditID != "" && reply.CreditID != creditID ||
		reply.RequestID != "" && reply.RequestID != key ||
		reply.Error != nil && string(reply.Error) != "null" ||
		reply.Windows != nil && (string(reply.Windows) == "null" || json.Unmarshal(reply.Windows, &windows) != nil) {
		return provider.RefillResult{}, provider.ErrRefillUnknown
	}
	outcome := map[string]string{
		"reset":            "reset",
		"already_redeemed": "alreadyRedeemed",
		"nothing_to_reset": "nothingToReset",
		"no_credit":        "noCredit",
	}[reply.Code]
	if err := finishRefill(&result, creditID, outcome); err != nil {
		return provider.RefillResult{}, err
	}
	return result, nil
}

type whamCredits struct {
	AccountID      string `json:"account_id"`
	AvailableCount *int   `json:"available_count"`
	Error          json.RawMessage
	Credits        []struct {
		ID, Status string
		ResetType  string          `json:"reset_type"`
		GrantedAt  json.RawMessage `json:"granted_at"`
		ExpiresAt  json.RawMessage `json:"expires_at"`
		RedeemedAt json.RawMessage `json:"redeemed_at"`
	}
}

func (w *whamCredits) validated(login *credentialDocument) (provider.RefillResult, error) {
	if w.AccountID != "" && w.AccountID != login.workspace || w.Error != nil && string(w.Error) != "null" || w.Credits == nil {
		return provider.RefillResult{}, provider.ErrRefillRead
	}
	list := creditList{AvailableCount: w.AvailableCount}
	for _, row := range w.Credits {
		// WHAM dates are RFC3339 strings. Numeric epochs belong to the native RPC.
		if len(row.GrantedAt) == 0 || row.GrantedAt[0] != '"' ||
			len(row.ExpiresAt) != 0 && string(row.ExpiresAt) != "null" && row.ExpiresAt[0] != '"' ||
			row.Status == "" || row.ResetType == "" ||
			row.Status == "available" && row.RedeemedAt != nil && string(row.RedeemedAt) != "null" {
			return provider.RefillResult{}, provider.ErrRefillRead
		}
		kind := "unknown"
		if row.ResetType == "codex_rate_limits" {
			kind = "codexRateLimits"
		}
		status := row.Status
		if status != "available" && status != "redeemed" {
			status = "unknown"
		}
		list.Credits = append(list.Credits, creditEntry{
			ID: row.ID, Status: status, ResetType: kind, GrantedAt: row.GrantedAt, ExpiresAt: row.ExpiresAt,
		})
	}
	return list.validated(&login.activeLogin)
}

// One round trip, no redirects or retries. Close the list response before
// reserving another connection on a proxy with a single available slot.
func creditRequest(ctx context.Context, transport http.RoundTripper, login *credentialDocument, endpoint string, body []byte, authorize func() error, reply any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	method := http.MethodGet
	var data io.Reader
	if body != nil {
		method, data = http.MethodPost, bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, data)
	if err != nil || ctx.Err() != nil || !login.expiry.After(time.Now()) {
		return provider.ErrRefillRead
	}
	setWHAMHeaders(req, login.Tokens.Access, login.workspace)
	failure := provider.ErrRefillRead
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		if err := authorize(); err != nil {
			return err
		}
		failure = provider.ErrRefillUnknown
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		// Only known pre-send failures rule out redemption. Never return a
		// raw transport error, which might contain credentials.
		for _, cause := range []error{proxy.ErrProxyBusy, proxy.ErrProxyUnavailable, proxy.ErrInvalidConfig, proxy.ErrInvalidRoute} {
			if errors.Is(err, cause) {
				return cause
			}
		}
		if method == http.MethodGet && errors.Is(err, proxy.ErrUpstreamUnavailable) {
			return proxy.ErrUpstreamUnavailable
		}
		return failure
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return failure
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxUsageBody+1))
	if err != nil || len(raw) > maxUsageBody || json.Unmarshal(raw, reply) != nil {
		return failure
	}
	return nil
}
