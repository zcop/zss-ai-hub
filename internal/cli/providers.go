package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/codex"
)

func listProviders(out io.Writer, jsonOutput bool) error {
	catalog := providers.List()
	if jsonOutput {
		return json.NewEncoder(out).Encode(struct {
			Providers []providers.Info `json:"providers"`
		}{catalog})
	}
	for _, p := range catalog {
		if _, err := fmt.Fprintf(out, "%-12s %-20s %s\n", p.ID, p.Name, p.Status); err != nil {
			return err
		}
	}
	return nil
}

func providerCommand(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	if len(args) == 0 {
		return errors.New("select a provider, run zai providers")
	}
	c, err := commandsFor(args[0])
	if err != nil {
		return err
	}
	return c.run(ctx, command, args[1:], terminal)
}

// Resolve before parsing provider-specific flags or opening a catalog.
// Each provider owns the initialization of its optional relay.
type providerCommands interface {
	run(context.Context, string, []string, manager.Terminal) error
	openManager() (*manager.Manager, error)
}

func commandsFor(id string) (providerCommands, error) {
	if id == "agy" {
		id = "antigravity"
	}
	adapter, err := providers.Resolve(id)
	if err != nil {
		return nil, err
	}
	switch a := adapter.(type) {
	case antigravity.Adapter:
		return agyCommands{adapter: a}, nil
	case codex.Adapter:
		return codexCommands{adapter: a}, nil
	default:
		return nil, fmt.Errorf("%s commands are unavailable", adapter.ID())
	}
}

func managerRoot() (string, error) {
	root := os.Getenv("ZAI_HOME")
	if root == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(configDir, "zai")
	}
	return filepath.Abs(root)
}

// Commands without a provider argument still target the Codex catalog.
func codexManager() (*manager.Manager, error) {
	c, err := commandsFor("codex")
	if err != nil {
		return nil, err
	}
	return c.openManager()
}
