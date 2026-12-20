// Package antigravity manages private, file-backed homes for the native AGY
// worker. It never signs in or looks up the user's desktop keyring.
package antigravity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"zss.local/zai/internal/manager/provider"
)

type Adapter struct {
	// SharedHistory opts a new profile into the local shared directory.
	// Only an explicit import with history sharing sets this field.
	SharedHistory bool
}

var _ provider.Adapter = Adapter{}

func (Adapter) ID() string { return "antigravity" }

// An implicit home could be a live desktop login or the Python manager's
// working directory. Only import a saved .gemini directory selected by name.
func (Adapter) DefaultHome() (string, error) {
	return "", errors.New("Antigravity requires an explicit saved .gemini directory")
}

type login struct {
	Unified bool   `json:"unified"`
	IDEmail string `json:"id_token_email"`
	Email   string `json:"email"`
	Token   struct {
		Access  string     `json:"access_token"`
		Refresh string     `json:"refresh_token"`
		Email   string     `json:"email"`
		Expiry  *time.Time `json:"expiry"`
	} `json:"token"`
}

func parseLogin(raw []byte) (login, error) {
	var doc login
	if !utf8.Valid(raw) || json.Unmarshal(raw, &doc) != nil || strings.TrimSpace(doc.Token.Access) == "" {
		return login{}, provider.ErrInvalidCredentials
	}
	if expiry := doc.Token.Expiry; expiry != nil && (expiry.IsZero() || expiry.UTC().Year() < 1 || expiry.UTC().Year() > 9999) {
		return login{}, provider.ErrInvalidCredentials
	}
	return doc, nil
}

// These are local continuity checks. Only AGY can establish live validity.
// Older logins can lack an email. In that case pin the grant across access
// token renewals and require a new import if the refresh grant changes.
func (d login) info() (provider.CredentialInfo, error) {
	var email string
	for _, candidate := range []string{d.IDEmail, d.Email, d.Token.Email} {
		value := strings.ToLower(strings.TrimSpace(candidate))
		if value == "" {
			continue
		}
		user, domain, ok := strings.Cut(value, "@")
		if !ok || user == "" || domain == "" || strings.ContainsAny(domain, "@") ||
			strings.ContainsAny(value, " \r\n\t") || email != "" && email != value {
			return provider.CredentialInfo{}, provider.ErrInvalidCredentials
		}
		email = value
	}
	var identity string
	switch {
	case email != "":
		identity = "email:" + email
	case strings.TrimSpace(d.Token.Refresh) != "":
		identity = "grant:" + d.Token.Refresh
	default:
		return provider.CredentialInfo{}, provider.ErrInvalidCredentials
	}
	// Keep even the transient CredentialInfo free of email and token text.
	// The catalog stores only its usual provider-scoped keyed digest.
	digest := sha256.Sum256([]byte(identity))
	return provider.CredentialInfo{
		Mode: "google_oauth", Identity: hex.EncodeToString(digest[:]), ExpiresAt: d.Token.Expiry,
	}, nil
}

func (Adapter) ParseCredentials(raw []byte) (provider.CredentialInfo, error) {
	doc, err := parseLogin(raw)
	if err != nil {
		return provider.CredentialInfo{}, err
	}
	return doc.info()
}
