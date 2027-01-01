package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadAccessTokenAndExpiring(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", cliDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	raw, err := json.Marshal(map[string]any{
		"unified":        true,
		"id_token_email": "user@example.com",
		"token": map[string]any{
			"access_token":  "test-access-token",
			"refresh_token": "test-refresh-token",
			"expiry":        expiry.Format(time.RFC3339),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, unifiedToken), raw, 0600); err != nil {
		t.Fatal(err)
	}

	tok, err := LoadAccessToken(home)
	if err != nil {
		t.Fatalf("LoadAccessToken failed: %v", err)
	}
	if tok.Token != "test-access-token" {
		t.Fatalf("unexpected token: %q", tok.Token)
	}
	if tok.Expiry == nil || !tok.Expiry.Equal(expiry) {
		t.Fatalf("unexpected expiry: got %v, want %v", tok.Expiry, expiry)
	}
	if tok.Expiring(time.Now().UTC(), 2*time.Minute) {
		t.Fatal("expected token valid for 30m not to be expiring within 2m")
	}
	if !tok.Expiring(expiry.Add(-1*time.Minute), 2*time.Minute) {
		t.Fatal("expected token valid for 1m to be expiring within 2m")
	}
	if !(AccessToken{}).Expiring(time.Now().UTC(), 0) {
		t.Fatal("expected empty token to be expiring")
	}
}
