package codex

import (
	"encoding/json"
	"regexp"
	"strings"

	"zss.local/zai/internal/manager/provider"
)

// Restrict local claims to printable, bounded fields. JWT payloads are
// untrusted input even after the local identity comparison succeeds.
var (
	identityID    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_|-]{0,127}$`)
	identityEmail = regexp.MustCompile(`^[A-Za-z0-9_+%'-][A-Za-z0-9._+%'-]{0,63}@[A-Za-z0-9][A-Za-z0-9.-]{0,188}$`)
	identityPlan  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)
)

// ParseIdentity receives the same document and mode accepted by the local
// credential check. API keys do not establish a ChatGPT identity.
func (Adapter) ParseIdentity(raw []byte, mode string) (provider.AccountIdentity, error) {
	if mode != "chatgpt" {
		return provider.AccountIdentity{}, nil
	}
	var auth activeLogin
	if json.Unmarshal(raw, &auth) != nil {
		return provider.AccountIdentity{}, provider.ErrInvalidCredentials
	}
	access, id := decodeClaims(auth.Tokens.Access), decodeClaims(auth.Tokens.ID)
	user, workspace, err := chatGPTClaims(auth.Tokens.AccountID, access, id)
	if err != nil {
		return provider.AccountIdentity{}, err
	}
	// The ID token usually carries email. The access token is the preferred
	// source for plan information, which can change between sign-ins.
	email := claimText(id.Email, id.profileEmail(), access.Email, access.profileEmail())
	plan := claimText(access.Auth.Plan, access.Plan, id.Auth.Plan, id.Plan)
	return provider.AccountIdentity{
		UserID:      auth.displayClaim(user, identityID),
		WorkspaceID: auth.displayClaim(workspace, identityID),
		Email:       auth.displayClaim(email, identityEmail),
		Plan:        strings.ToLower(auth.displayClaim(plan, identityPlan)),
	}, nil
}

func (c tokenClaims) profileEmail() json.RawMessage {
	var profile struct {
		Email json.RawMessage `json:"email"`
	}
	if json.Unmarshal(c.Profile, &profile) != nil {
		return nil
	}
	return profile.Email
}

func claimText(fields ...json.RawMessage) string {
	for _, field := range fields {
		var text string
		if json.Unmarshal(field, &text) == nil && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

func (a *activeLogin) displayClaim(value string, pattern *regexp.Regexp) string {
	if !pattern.MatchString(value) || strings.HasPrefix(strings.ToLower(value), "sk-") {
		return ""
	}
	for _, secret := range []string{a.APIKey, a.Tokens.ID, a.Tokens.Access, a.Tokens.Refresh} {
		secret = strings.TrimSpace(secret)
		if secret != "" && (value == secret || len(secret) >= 8 && strings.Contains(value, secret)) {
			return ""
		}
	}
	return value
}
