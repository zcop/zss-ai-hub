//go:build linux || darwin

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// ModelCacheKey changes with the Codex executable and local settings used
// for discovery. The manager combines it with the current login.
func (Adapter) ModelCacheKey(home string) string {
	cmd, err := command(context.Background())
	if err != nil {
		return ""
	}
	path, err := filepath.EvalSymlinks(cmd.Path)
	if err != nil {
		return ""
	}
	executable, err := os.Stat(path)
	if err != nil || !executable.Mode().IsRegular() {
		return ""
	}
	key := fmt.Sprintf("%s\x00%d\x00%d", path, executable.Size(), executable.ModTime().UnixNano())
	settings, err := os.Stat(filepath.Join(home, "config.toml"))
	if errors.Is(err, os.ErrNotExist) {
		return key
	}
	if err != nil || !settings.Mode().IsRegular() {
		return ""
	}
	return fmt.Sprintf("%s\x00%d\x00%d", key, settings.Size(), settings.ModTime().UnixNano())
}

var (
	errModelList = errors.New("Codex could not list models for the selected profile")
	modelID      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)
	modelName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 .+()_-]{0,127}$`)
)

// ListModels reads the selected provider's catalog. No chat, inference
// request, forced refresh or credential copy is needed for discovery.
func (a Adapter) ListModels(ctx context.Context, home string, expected []byte) ([]provider.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := a.ParseCredentials(expected)
	if err != nil {
		return nil, err
	}
	var auth activeLogin
	if json.Unmarshal(expected, &auth) != nil {
		return nil, provider.ErrInvalidCredentials
	}
	var workspace string
	switch info.Mode {
	case "chatgpt":
		login, err := renewalLogin(expected)
		if err != nil || login.user == "" || login.workspace == "" || strings.TrimSpace(login.Tokens.Access) == "" {
			return nil, errors.New("model discovery requires a known ChatGPT user and workspace")
		}
		if info.ExpiresAt != nil && !info.ExpiresAt.After(time.Now()) {
			return nil, errors.New("the Codex login has expired, refresh usage or sign in again")
		}
		workspace = login.workspace
	case "apikey":
		if auth.Tokens.Access != "" || auth.Tokens.Refresh != "" || auth.Tokens.ID != "" {
			return nil, provider.ErrInvalidCredentials
		}
	default:
		return nil, provider.ErrInvalidCredentials
	}
	var models []provider.Model
	err = a.withProfileRPC(ctx, home, expected, info.Mode, workspace, errModelList, func(rpc *daemonRPC) error {
		var listErr error
		models, listErr = rpc.visibleModels(&auth)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	return models, nil
}

func (rpc *daemonRPC) visibleModels(auth *activeLogin) ([]provider.Model, error) {
	params := map[string]any{"limit": 100, "includeHidden": false, "modelProvider": "openai"}
	models := []provider.Model{}
	seenIDs := make(map[string]bool)
	seenCursors := make(map[string]bool)
	for page := 0; page < 64; page++ {
		var result struct {
			Data []struct {
				ID, Model, DisplayName string
				Hidden, IsDefault      bool
			}
			NextCursor *string
		}
		if rpc.call("model/list", params, &result) != nil || result.Data == nil || len(result.Data) > 1024 {
			return nil, errModelList
		}
		for _, item := range result.Data {
			if item.Hidden {
				continue
			}
			id := item.ID
			if id == "" {
				id = item.Model
			}
			id = auth.displayClaim(id, modelID)
			if id == "" || seenIDs[id] {
				continue
			}
			seenIDs[id] = true
			name := auth.displayClaim(item.DisplayName, modelName)
			if name == "" || strings.Contains(strings.ToLower(name), "sk-") {
				name = id
			}
			models = append(models, provider.Model{ID: id, Name: name, IsDefault: item.IsDefault})
		}
		if result.NextCursor == nil {
			return models, nil
		}
		cursor := *result.NextCursor
		if cursor == "" || len(cursor) > 2048 || seenCursors[cursor] {
			return nil, errModelList
		}
		seenCursors[cursor] = true
		params["cursor"] = cursor
	}
	return nil, errModelList
}
