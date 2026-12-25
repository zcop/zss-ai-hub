package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/proxy"
)

const (
	usageURL     = "https://chatgpt.com/backend-api/wham/usage"
	maxUsageBody = 512 << 10
)

// CheckUsage only reads quota. Codex owns token renewal. The manager can
// retry with a newer validated file if Codex rotated it during this check.
func (a Adapter) CheckUsage(ctx context.Context, raw []byte) (provider.UsageResult, error) {
	return a.usageWithFallback(ctx, raw, http.DefaultTransport)
}

// A proxied check has no app-server fallback, which could use a different
// transport. It returns typed proxy failures separately from HTTP results.
func (a Adapter) CheckRoutedUsage(ctx context.Context, raw []byte, transport http.RoundTripper) (provider.UsageResult, error) {
	origin := chatGPTOrigin(raw)
	result, err := a.checkUsageAt(ctx, raw, transport, origin+"/backend-api/wham/usage")
	if result.Health == "network_error" {
		return provider.UsageResult{Health: "proxy_error"}, err
	}
	return result, err
}

// A missing endpoint or unreadable usage format can be a client compatibility
// problem. Preserve service, permission and throttling errors verbatim. Only a
// successful fallback with ordinary Codex quota replaces a direct observation.
func (a Adapter) usageWithFallback(ctx context.Context, raw []byte, transport http.RoundTripper) (provider.UsageResult, error) {
	direct, err := a.checkUsage(ctx, raw, transport)
	if err != nil || direct.RetryAt != nil {
		return direct, err
	}
	switch direct.HTTPStatus {
	case http.StatusOK:
		if direct.Health != "invalid_response" && direct.Health != "unsupported" {
			return direct, nil
		}
	case http.StatusNoContent, http.StatusNotFound, http.StatusMethodNotAllowed:
	default:
		return direct, nil
	}
	if fallback := a.appServerUsage(ctx, raw); fallback.Health == "ready" {
		if direct.HTTPStatus == http.StatusOK && direct.Health == "unsupported" {
			retainReview(&fallback, direct)
			if fallback.ResetCredits == nil {
				fallback.ResetCredits = direct.ResetCredits
			}
		}
		return fallback, ctx.Err()
	}
	return direct, ctx.Err()
}

func (a Adapter) checkUsage(ctx context.Context, raw []byte, transport http.RoundTripper) (provider.UsageResult, error) {
	return a.checkUsageAt(ctx, raw, transport, usageURL)
}

func (a Adapter) checkUsageAt(ctx context.Context, raw []byte, transport http.RoundTripper, endpoint string) (provider.UsageResult, error) {
	if err := ctx.Err(); err != nil {
		return provider.UsageResult{}, err
	}
	info, err := a.ParseCredentials(raw)
	if err != nil {
		return provider.UsageResult{}, err
	}
	if info.Mode != "chatgpt" {
		return provider.UsageResult{Health: "unsupported"}, nil
	}
	var auth activeLogin
	if json.Unmarshal(raw, &auth) != nil {
		return provider.UsageResult{}, provider.ErrInvalidCredentials
	}
	access := strings.TrimSpace(auth.Tokens.Access)
	if access == "" || (info.ExpiresAt != nil && !info.ExpiresAt.After(time.Now())) {
		return provider.UsageResult{Health: "auth_required"}, nil
	}
	_, workspace, err := chatGPTClaims(auth.Tokens.AccountID, decodeClaims(access), decodeClaims(auth.Tokens.ID))
	if err != nil {
		return provider.UsageResult{}, err
	}

	// Use a single round trip to the fixed endpoint. Neither redirects nor
	// credentials from the caller's shell may change the account being checked.
	deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(deadline, http.MethodGet, endpoint, nil)
	if err != nil {
		return provider.UsageResult{}, err
	}
	setWHAMHeaders(req, access, workspace)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		if errors.Is(err, proxy.ErrProxyUnavailable) || errors.Is(err, proxy.ErrUpstreamUnavailable) ||
			errors.Is(err, proxy.ErrProxyBusy) {
			return provider.UsageResult{Health: "proxy_error"}, err
		}
		// Transport errors can include proxy credentials and request headers.
		return provider.UsageResult{Health: "network_error"}, ctx.Err()
	}
	defer resp.Body.Close()

	result := provider.UsageResult{HTTPStatus: resp.StatusCode}
	if resp.StatusCode != http.StatusOK {
		result.Health = usageHealth(resp.StatusCode)
		result.RetryAt = usageRetryAt(resp.Header.Get("Retry-After"), time.Now())
		if resp.StatusCode == http.StatusTooManyRequests {
			// A rejected check can explain the limit but cannot refresh balances.
			body, err := io.ReadAll(io.LimitReader(resp.Body, maxUsageBody+1))
			if err == nil && len(body) <= maxUsageBody {
				limit := a.InspectRelayLimit(resp.Header, body)
				result.LimitReason, result.LimitResetAt = limit.Reason, limit.ResetAt
			}
		}
		return result, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUsageBody+1))
	if err != nil {
		result.Health = "network_error"
		return result, ctx.Err()
	}
	if len(body) > maxUsageBody {
		result.Health = "invalid_response"
		return result, nil
	}
	result = parseUsage(body, time.Now().UTC(), access, auth.Tokens.Refresh, auth.Tokens.ID)
	result.HTTPStatus = resp.StatusCode
	return result, nil
}

func usageHealth(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "auth_required"
	case status == http.StatusForbidden:
		return "forbidden"
	case status == http.StatusTooManyRequests:
		return "rate_limited"
	case status >= 500 && status < 600:
		return "unavailable"
	case status == http.StatusNoContent:
		return "unsupported"
	default:
		return "error"
	}
}

func usageRetryAt(header string, now time.Time) *time.Time {
	header = strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(header, 10, 32); err == nil {
		return utcTime(now.Add(time.Duration(seconds) * time.Second))
	}
	if retry, err := http.ParseTime(header); err == nil && retry.After(now) {
		return utcTime(retry)
	}
	return nil
}

func setWHAMHeaders(req *http.Request, access, workspace string) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("User-Agent", "zai")
	if workspace != "" {
		req.Header.Set("ChatGPT-Account-Id", workspace)
	}
	if req.URL.Hostname() == "gov.chatgpt.com" {
		req.Header.Set("X-OpenAI-Fedramp", "true")
	}
}
