package codex

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"zss.local/zai/internal/manager/provider"
)

type activeLogin struct {
	Mode        string          `json:"auth_mode"`
	APIKey      string          `json:"OPENAI_API_KEY"`
	LastRefresh json.RawMessage `json:"last_refresh"`
	Tokens      struct {
		Access    string `json:"access_token"`
		Refresh   string `json:"refresh_token"`
		ID        string `json:"id_token"`
		AccountID string `json:"account_id"`
	} `json:"tokens"`
}

// Decode only the active grant. Unknown fields and inactive sessions are
// retained verbatim by the caller when switching the original document.
type credentialDocument struct {
	activeLogin
	fields          map[string]json.RawMessage
	user, workspace string
	expiry          *time.Time
}

func (d credentialDocument) hasAccessAndRefresh() bool {
	return strings.TrimSpace(d.Tokens.Access) != "" && strings.TrimSpace(d.Tokens.Refresh) != ""
}

func readCredentialDocument(raw []byte) (credentialDocument, error) {
	var d credentialDocument
	if !utf8.Valid(raw) || json.Unmarshal(raw, &d.fields) != nil || d.fields == nil || json.Unmarshal(raw, &d.activeLogin) != nil {
		return d, provider.ErrInvalidCredentials
	}
	for _, key := range []string{"agent_identity", "personal_access_token", "bedrock_api_key", "bedrock_access_keys"} {
		if value := d.fields[key]; value != nil && string(value) != "null" {
			return d, errRenewalMode
		}
	}
	return d, nil
}

// ParseCredentials reads only the active login. It never serializes the
// document back to disk, so unknown fields and other sessions remain intact.
func (Adapter) ParseCredentials(raw []byte) (provider.CredentialInfo, error) {
	var auth activeLogin
	if !utf8.Valid(raw) || json.Unmarshal(raw, &auth) != nil {
		return provider.CredentialInfo{}, provider.ErrInvalidCredentials
	}
	hasToken := strings.TrimSpace(auth.Tokens.Access) != "" || strings.TrimSpace(auth.Tokens.Refresh) != ""
	hasKey := strings.TrimSpace(auth.APIKey) != ""
	mode := strings.ToLower(strings.TrimSpace(auth.Mode))
	var info provider.CredentialInfo
	switch {
	case hasKey && (mode == "apikey" || mode == "" && !hasToken):
		info.Mode = "apikey"
	case hasToken && (mode == "chatgpt" || mode == "oauth" || mode == "" && !hasKey):
		info.Mode = "chatgpt"
		access := decodeClaims(auth.Tokens.Access)
		id := decodeClaims(auth.Tokens.ID)
		user, workspace, err := chatGPTClaims(auth.Tokens.AccountID, access, id)
		if err != nil {
			return provider.CredentialInfo{}, err
		}
		if user != "" && workspace != "" {
			// An encoded pair has no delimiter collisions, even for unusual IDs.
			identity, _ := json.Marshal([2]string{user, workspace})
			info.Identity = string(identity)
		}
		info.ExpiresAt = access.expiresAt()
	default:
		return provider.CredentialInfo{}, provider.ErrInvalidCredentials
	}
	var refresh time.Time
	if json.Unmarshal(auth.LastRefresh, &refresh) == nil {
		info.LastTokenRefresh = utcTime(refresh)
	}
	return info, nil
}

// Converting an offset to UTC can put even a parsed date outside the range
// that our JSON and catalog timestamps can represent.
func utcTime(value time.Time) *time.Time {
	value = value.UTC()
	if value.IsZero() || value.Year() < 1 || value.Year() > 9999 {
		return nil
	}
	return &value
}

type tokenClaims struct {
	Subject   string          `json:"sub"`
	UserID    string          `json:"chatgpt_user_id"`
	AccountID string          `json:"chatgpt_account_id"`
	Expiry    json.RawMessage `json:"exp"`
	Email     json.RawMessage `json:"email"`
	Profile   json.RawMessage `json:"https://api.openai.com/profile"`
	Plan      json.RawMessage `json:"chatgpt_plan_type"`
	Auth      struct {
		Plan             json.RawMessage `json:"chatgpt_plan_type"`
		ChatGPTUserID    string          `json:"chatgpt_user_id"`
		UserID           string          `json:"user_id"`
		ChatGPTAccountID string          `json:"chatgpt_account_id"`
		AccountID        string          `json:"account_id"`
		FedRAMP          bool            `json:"chatgpt_account_is_fedramp"`
	} `json:"https://api.openai.com/auth"`
}

// JWT claims are local consistency hints. Only the provider can authenticate
// the tokens. Opaque tokens carry no usable claims for this comparison.
func decodeClaims(token string) tokenClaims {
	_, rest, ok := strings.Cut(strings.TrimSpace(token), ".")
	payload, signature, found := strings.Cut(rest, ".")
	if !ok || !found || strings.Contains(signature, ".") {
		return tokenClaims{}
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(payload, "="))
	var claims tokenClaims
	if err != nil || json.Unmarshal(decoded, &claims) != nil {
		return tokenClaims{}
	}
	return claims
}

func (claims tokenClaims) expiresAt() *time.Time {
	var exp *int64
	if json.Unmarshal(claims.Expiry, &exp) != nil || exp == nil {
		return nil
	}
	return utcTime(time.Unix(*exp, 0))
}

func chatGPTClaims(accountID string, access, id tokenClaims) (string, string, error) {
	workspace, err := consistentClaim(accountID, access.Auth.ChatGPTAccountID, access.Auth.AccountID,
		access.AccountID, id.Auth.ChatGPTAccountID, id.Auth.AccountID, id.AccountID)
	if err != nil {
		return "", "", err
	}
	user, err := consistentClaim(access.Auth.ChatGPTUserID, access.Auth.UserID, access.UserID,
		id.Auth.ChatGPTUserID, id.Auth.UserID, id.UserID)
	if err == nil && user == "" {
		user, err = consistentClaim(access.Subject, id.Subject)
	}
	return user, workspace, err
}

func consistentClaim(values ...string) (string, error) {
	var result string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if result != "" && result != value {
			return "", provider.ErrInvalidCredentials
		}
		result = value
	}
	return result, nil
}
