package antigravity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPrivateEnvironmentForcesFileTokenStorage(t *testing.T) {
	env := privateEnvironment(t.TempDir())
	if !slices.Contains(env, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1") {
		t.Fatalf("privateEnvironment missing AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1: %v", env)
	}
	if !slices.Contains(env, "DBUS_SESSION_BUS_ADDRESS=disabled:") {
		t.Fatalf("privateEnvironment missing DBUS_SESSION_BUS_ADDRESS=disabled:: %v", env)
	}
}

func TestStageWorkerHomeUnifiedAndMarker(t *testing.T) {
	source := filepath.Join(t.TempDir(), ".gemini")
	srcCLI := filepath.Join(source, cliDir)
	if err := os.MkdirAll(srcCLI, 0700); err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"unified":true,"id_token_email":"user@example.com","token":{"access_token":"tok","refresh_token":"ref","expiry":"2026-12-31T12:00:00Z"}}`)
	if err := os.WriteFile(filepath.Join(srcCLI, unifiedToken), payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcCLI, sessionMarker), nil, 0600); err != nil {
		t.Fatal(err)
	}

	home := filepath.Join(t.TempDir(), "profile")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	var a Adapter
	if err := a.StageWorkerHome(context.Background(), home, source); err != nil {
		t.Fatalf("StageWorkerHome failed: %v", err)
	}
	if err := a.CheckStorage(home); err != nil {
		t.Fatalf("CheckStorage failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(home, ".gemini", cliDir, unifiedToken))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("staged token mismatch: got %q", got)
	}
	markerInfo, err := os.Lstat(filepath.Join(home, ".gemini", cliDir, sessionMarker))
	if err != nil {
		t.Fatalf("missing staged session marker: %v", err)
	}
	if markerInfo.Size() != 0 {
		t.Fatalf("expected empty session marker, got size %d", markerInfo.Size())
	}
}

func TestStageWorkerHomeRejectsKeyringOnlyMarker(t *testing.T) {
	source := filepath.Join(t.TempDir(), ".gemini")
	if err := os.MkdirAll(filepath.Join(source, cliDir, "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "antigravity-unified-session"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	home := filepath.Join(t.TempDir(), "profile")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	var a Adapter
	err := a.StageWorkerHome(context.Background(), home, source)
	if !errors.Is(err, errLayout) {
		t.Fatalf("expected errLayout, got %v", err)
	}
}

func TestLoadLoginRejectsInvalidLayouts(t *testing.T) {
	unifiedJSON := []byte(`{"unified":true,"id_token_email":"user@example.com","token":{"access_token":"tok","refresh_token":"ref"}}`)
	legacyJSON := []byte(`{"unified":false,"id_token_email":"user@example.com","token":{"access_token":"tok","refresh_token":"ref"}}`)

	t.Run("both tokens present", func(t *testing.T) {
		gemini := filepath.Join(t.TempDir(), ".gemini")
		dir := filepath.Join(gemini, cliDir)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, unifiedToken), unifiedJSON, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, legacyToken), legacyJSON, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadLogin(gemini, false); !errors.Is(err, errLayout) {
			t.Fatalf("expected errLayout, got %v", err)
		}
	})

	t.Run("non-empty session marker", func(t *testing.T) {
		gemini := filepath.Join(t.TempDir(), ".gemini")
		dir := filepath.Join(gemini, cliDir)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, unifiedToken), unifiedJSON, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sessionMarker), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadLogin(gemini, false); !errors.Is(err, errLayout) {
			t.Fatalf("expected errLayout, got %v", err)
		}
	})
}
