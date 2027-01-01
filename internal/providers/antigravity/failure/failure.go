// Package failure reduces native AGY diagnostics to safe, structured evidence.
// Neither the original text nor provider-supplied links leave this boundary.
package failure

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

type Info struct {
	Health     string
	HTTPStatus int
}

var (
	attempt  = regexp.MustCompile(`^API error \(attempt [0-9]+\):\s*`)
	rpc      = regexp.MustCompile(`^([A-Z_]+) \(code ([45][0-9][0-9])\):\s*`)
	httpCode = regexp.MustCompile(`^(?:HTTP(?:/\d(?:\.\d)?)? )?([45][0-9][0-9])(?:\s|:|$)`)
)

// Parse accepts the native error field, never generated content. Match the
// leading explanation only. AGY sometimes quotes a quota error inside an
// overload message, even with identical short_error diagnostics.
func Parse(message string) Info {
	s := strings.TrimSpace(message)
	if len(s) > 16<<10 {
		return Info{}
	}
	s = attempt.ReplaceAllString(s, "")
	s = strings.TrimPrefix(s, "failed to retrieve user quota summary: ")
	var code int
	if m := rpc.FindStringSubmatch(s); m != nil {
		code, _ = strconv.Atoi(m[2])
		s = s[len(m[0]):]
	} else if m := httpCode.FindStringSubmatch(s); m != nil {
		code, _ = strconv.Atoi(m[1])
		s = s[len(m[0]):]
	}
	s = strings.ToLower(strings.TrimSpace(s))
	health := explanation(s)
	switch code {
	case 0:
	case 401:
		health = "auth_required"
	case 403:
		if health != "verification_required" {
			health = "forbidden"
		}
	case 429:
		if health != "capacity" {
			health = "rate_limited"
		}
	default:
		if code >= 500 {
			if health != "capacity" {
				health = "unavailable"
			}
		} else if health != "model_error" {
			health = "request_error"
		}
	}
	return Info{Health: health, HTTPStatus: code}
}

func explanation(s string) string {
	sentence, _, _ := strings.Cut(s, ".")
	switch sentence {
	case "usage is not available with an enterprise llm gateway":
		return "unsupported"
	case "verification required", "please verify your account to continue", "validation_required":
		return "verification_required"
	case "request had invalid authentication credentials", "unauthenticated", "invalid_grant",
		"token has been expired or revoked", "authentication required", "please sign in to view account usage":
		return "auth_required"
	case "permission denied", "permission_denied", "access denied", "forbidden":
		return "forbidden"
	case "model name is invalid", "model not found":
		return "model_error"
	case "too many requests", "rate limit exceeded", "rate_limit_exceeded", "resource_exhausted":
		return "rate_limited"
	case "unavailable", "service unavailable", "bad gateway", "gateway timeout", "internal error encountered":
		return "unavailable"
	case "deadline_exceeded", "context deadline exceeded", "deadline exceeded":
		return "timeout"
	}
	switch {
	case strings.HasPrefix(s, "our servers are experiencing high traffic"),
		strings.HasPrefix(s, "model is at capacity"), strings.HasPrefix(s, "no capacity available for model"),
		s == "model_capacity_exhausted":
		return "capacity"
	case strings.HasPrefix(s, "invalid model selection (--model "):
		return "model_error"
	case strings.HasPrefix(s, "not signed in;"), strings.HasPrefix(s, "invalid_grant:"),
		strings.HasPrefix(s, `oauth2: "invalid_grant"`):
		return "auth_required"
	case strings.Contains(s, "not eligible for antigravity"):
		return "ineligible"
	case strings.HasPrefix(s, "print timeout after "):
		return "timeout"
	case strings.HasPrefix(s, "request failed:"), strings.HasPrefix(s, "post \""), strings.HasPrefix(s, "get \""),
		strings.HasPrefix(s, "dial tcp "), strings.HasPrefix(s, "read tcp "):
		for _, cause := range []string{": eof", "unexpected eof", "connection reset", "connection refused",
			"no such host", "network is unreachable", "i/o timeout", "context deadline exceeded", "tls handshake timeout"} {
			if strings.Contains(s, cause) {
				return "network_error"
			}
		}
	}
	return ""
}

// ParseDiagnostic reads individual native CLI lines. A print timeout
// describes an incomplete turn even when the process has exited with 0.
func ParseDiagnostic(line string) Info {
	if len(line) > 16<<10 {
		return Info{}
	}
	line = strings.TrimSpace(line)
	if msg, ok := strings.CutPrefix(line, "Error: "); ok {
		return Parse(msg)
	}
	raw, ok := strings.CutPrefix(line, "AGY_ERROR:")
	var d struct {
		Short  string `json:"short_error"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if !ok || json.Unmarshal([]byte(raw), &d) != nil {
		return Info{}
	}
	if d.Reason == "print_timeout" {
		return Info{Health: "timeout"}
	}
	info := Parse(d.Short)
	switch d.Reason {
	case "VALIDATION_REQUIRED":
		if info.HTTPStatus == 0 || info.HTTPStatus == 403 {
			info.Health = "verification_required"
		}
	case "MODEL_CAPACITY_EXHAUSTED":
		info.Health = "capacity"
	}
	if info.Health == "" {
		return Parse(d.Status)
	}
	return info
}
