package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"time"
)

var errRenewalMode = errors.New("re-login requires a saved ChatGPT profile and cannot renew API keys or other login types")

func (Adapter) CheckRenewalMode(mode string) error {
	if mode != "chatgpt" {
		return errRenewalMode
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return errors.New("safe Codex re-login currently requires Linux or macOS for daemon coordination and credential locking")
	}
	return nil
}

// PrepareRenewal replaces only the active ChatGPT grant. The manager also
// matches the new login against the catalog's last trusted identity, even
// when the original file or its active tokens are missing.
func (Adapter) PrepareRenewal(previous, fresh []byte) ([]byte, error) {
	next, err := renewalLogin(fresh)
	if err != nil || !next.hasAccessAndRefresh() || next.user == "" || next.workspace == "" {
		return nil, errors.New("Codex did not produce renewable ChatGPT credentials with a user and workspace")
	}
	if next.expiry != nil && !next.expiry.After(time.Now()) {
		return nil, errors.New("Codex returned expired credentials, sign in again")
	}
	if len(bytes.TrimSpace(previous)) == 0 {
		return fresh, nil
	}

	current, err := renewalLogin(previous)
	if err != nil {
		if errors.Is(err, errRenewalMode) {
			return nil, errRenewalMode
		}
		return nil, errors.New("cannot safely renew this auth.json, back up and remove the damaged file first")
	}
	if (current.user != "" && current.user != next.user) || (current.workspace != "" && current.workspace != next.workspace) {
		return nil, errors.New("sign in with the ChatGPT user and workspace already saved for this profile")
	}
	if current.hasAccessAndRefresh() && (current.user == "" || current.workspace == "") {
		return nil, errors.New("cannot verify the current ChatGPT user and workspace")
	}

	// Codex stores inactive logins and active-session metadata alongside
	// the root grant. Preserve them, including fields unknown to this build.
	// Replace tokens as one unit so no old grant material survives.
	for key, value := range current.fields {
		switch key {
		case "auth_mode", "OPENAI_API_KEY", "tokens", "last_refresh":
			continue
		default:
			next.fields[key] = value
		}
	}
	return json.Marshal(next.fields)
}

func renewalLogin(raw []byte) (credentialDocument, error) {
	d, err := readCredentialDocument(raw)
	if err != nil {
		return d, err
	}
	err = d.readChatGPT()
	return d, err
}

func (d *credentialDocument) readChatGPT() error {
	switch strings.ToLower(strings.TrimSpace(d.Mode)) {
	case "", "chatgpt", "oauth":
	default:
		return errRenewalMode
	}
	if strings.TrimSpace(d.APIKey) != "" {
		return errRenewalMode
	}
	access := decodeClaims(d.Tokens.Access)
	d.expiry = access.expiresAt()
	var err error
	d.user, d.workspace, err = chatGPTClaims(d.Tokens.AccountID, access, decodeClaims(d.Tokens.ID))
	return err
}
