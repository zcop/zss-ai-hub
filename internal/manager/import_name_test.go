package manager

import (
	"context"
	"strings"
	"testing"

	"zss.local/zai/internal/manager/provider"
)

type stubEmailAdapter struct{}

func (stubEmailAdapter) ID() string                               { return "antigravity" }
func (stubEmailAdapter) DefaultHome() (string, error)             { return "", nil }
func (stubEmailAdapter) CredentialPath(home string) string        { return home + "/token" }
func (stubEmailAdapter) CheckStorage(string) error                { return nil }
func (stubEmailAdapter) ParseCredentials([]byte) (provider.CredentialInfo, error) {
	return provider.CredentialInfo{Mode: "google_oauth", Identity: "id"}, nil
}

func TestProfileNameAcceptsEmailAndRejectsTraversal(t *testing.T) {
	for _, good := range []string{"work", "scar17off", "alice@gmail.com", "alice.dev+1@sub.example.com"} {
		if !profileName.MatchString(good) || strings.Contains(good, "..") || strings.HasSuffix(good, ".") {
			t.Fatalf("expected %q to be valid", good)
		}
	}
	for _, bad := range []string{"@id", "-bad", "bad name", "a/b", "A@b.com", "a..b@c.com", "a@b."} {
		if profileName.MatchString(bad) && !strings.Contains(bad, "..") && !strings.HasSuffix(bad, ".") {
			t.Fatalf("expected %q to be invalid", bad)
		}
	}
}

func TestAllocateEmailName(t *testing.T) {
	root := t.TempDir()
	m, err := New(root, stubEmailAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	ctx := context.Background()
	got, err := m.allocateEmailName(ctx, "Alice.Dev@Gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	if got != "alice.dev@gmail.com" {
		t.Fatalf("got %q, want alice.dev@gmail.com", got)
	}

	// Simulate existing profile with that email.
	if _, err := m.db.Exec(`INSERT INTO profiles (id, provider, name, home_path, credential_path, enabled, refresh_interval_seconds) VALUES ('id1', 'antigravity', 'alice.dev@gmail.com', '/tmp/p1', '/tmp/p1/t', 1, 1800)`); err != nil {
		t.Fatal(err)
	}
	got2, err := m.allocateEmailName(ctx, "alice.dev@gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	if got2 != "alice.dev-2@gmail.com" {
		t.Fatalf("got %q, want alice.dev-2@gmail.com", got2)
	}

	// Empty email falls back to agy-<hex>.
	fallback, err := m.allocateEmailName(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(fallback, "agy-") || !profileName.MatchString(fallback) {
		t.Fatalf("unexpected fallback name: %q", fallback)
	}
}
