package antigravity

import (
	"context"
	"path/filepath"
	"time"
)

// AccessToken holds the short-lived OAuth bearer token read from a managed
// Antigravity profile home. It is kept in memory only and never logged.
type AccessToken struct {
	Token  string
	Expiry *time.Time
}

// Expiring reports whether the token is missing an expiry or will expire within margin.
func (t AccessToken) Expiring(now time.Time, margin time.Duration) bool {
	if t.Token == "" {
		return true
	}
	if t.Expiry == nil || t.Expiry.IsZero() {
		return false
	}
	return !t.Expiry.After(now.Add(margin))
}

// LoadAccessToken reads the current OAuth access token from a managed profile home.
func LoadAccessToken(home string) (AccessToken, error) {
	saved, err := loadLogin(filepath.Join(home, ".gemini"), true)
	if err != nil {
		return AccessToken{}, err
	}
	doc, err := parseLogin(saved.raw)
	if err != nil {
		return AccessToken{}, err
	}
	return AccessToken{Token: doc.Token.Access, Expiry: doc.Token.Expiry}, nil
}

// RefreshAccessToken delegates OAuth renewal to the native agy CLI inside the
// profile's private home (without embedding client credentials), then reloads
// the updated access token from disk.
func RefreshAccessToken(ctx context.Context, home string) (AccessToken, error) {
	saved, err := loadLogin(filepath.Join(home, ".gemini"), true)
	if err != nil {
		return AccessToken{}, err
	}
	refreshCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var a Adapter
	if _, err := a.probe(refreshCtx, home, saved.raw, "usage", "--json"); err != nil {
		return AccessToken{}, err
	}
	return LoadAccessToken(home)
}
