package codex

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxLoginURL = 8192

type browserCallback struct {
	redirect *url.URL
	state    string
}

// Discard parse errors. They can contain the entire URL, including its code.
func loginURL(value string) (*url.URL, url.Values, bool) {
	if len(value) > maxLoginURL || strings.Contains(value, "#") || strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) >= 0 {
		return nil, nil, false
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return nil, nil, false
	}
	query, err := url.ParseQuery(u.RawQuery)
	return u, query, err == nil
}

func parseBrowserCallback(authURL string) (browserCallback, error) {
	invalid := errors.New("Codex did not provide a valid loopback sign-in URL")
	auth, query, ok := loginURL(authURL)
	if !ok || auth.Scheme != "https" || len(query["redirect_uri"]) != 1 || len(query["state"]) != 1 || query.Get("state") == "" {
		return browserCallback{}, invalid
	}
	redirect, _, ok := loginURL(query.Get("redirect_uri"))
	if !ok || redirect.Scheme != "http" || redirect.EscapedPath() != "/auth/callback" || redirect.RawQuery != "" || redirect.ForceQuery {
		return browserCallback{}, invalid
	}
	switch redirect.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return browserCallback{}, invalid
	}
	if port, err := strconv.ParseUint(redirect.Port(), 10, 16); err != nil || port == 0 {
		return browserCallback{}, invalid
	}
	return browserCallback{redirect: redirect, state: query.Get("state")}, nil
}

// Only take the query from the pasted value. Use the exact listener announced
// by this Codex process and never use DNS, a proxy or a follow-up redirect.
func (c browserCallback) target(pasted string) (*url.URL, bool) {
	u, query, ok := loginURL(pasted)
	if !ok || u.Scheme != c.redirect.Scheme || u.Host != c.redirect.Host || u.EscapedPath() != c.redirect.EscapedPath() ||
		len(query["code"]) != 1 || query.Get("code") == "" || len(query["state"]) != 1 ||
		subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(c.state)) != 1 {
		return nil, false
	}
	target := *c.redirect
	if target.Hostname() == "localhost" {
		target.Host = net.JoinHostPort("127.0.0.1", target.Port())
	}
	target.RawQuery = u.RawQuery
	return &target, true
}

func deliverCallback(ctx context.Context, target *url.URL) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req := (&http.Request{Method: http.MethodGet, URL: target, Header: make(http.Header)}).WithContext(ctx)
	transport := &http.Transport{DisableKeepAlives: true}
	res, err := transport.RoundTrip(req)
	// The listener can close as the app-server emits its completion event.
	// Wait for the matching account/login/completed message in that case.
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	if err != nil {
		return errors.New("could not deliver the callback to Codex on this host")
	}
	res.Body.Close()
	if res.StatusCode >= 400 {
		return errors.New("Codex rejected the callback, start a new sign-in")
	}
	return nil
}
