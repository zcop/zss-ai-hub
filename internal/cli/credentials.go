package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"zss.local/zai/internal/manager"
)

func (c codexCommands) setCredentialStorage(ctx context.Context, args []string, out io.Writer, asJSON bool) error {
	if len(args) != 1 || args[0] != "file" && args[0] != "keyring" {
		return errors.New("usage: zai switch codex --storage file|keyring [--json]")
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	if m.RelayActive() {
		return errors.New("stop the proxy or relay before changing credential storage")
	}
	if err := m.EditWorkingConfig(ctx, func(home string) error {
		return c.adapter.ConfigureCredentialStorage(ctx, home, args[0])
	}); err != nil {
		return err
	}
	return c.credentialStatusCommand(out, asJSON)
}

func (c codexCommands) credentialStatusCommand(out io.Writer, asJSON bool) error {
	root, err := managerRoot()
	if err != nil {
		return err
	}
	home, err := manager.ReadWorkingHome(root, c.adapter)
	if err != nil {
		return err
	}
	status, err := c.adapter.CredentialStatusForHome(home)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(status)
	}
	if status.Error != "" {
		_, err = fmt.Fprintf(out, "Codex credential storage %s\t%s\n", status.Mode, status.Error)
	} else {
		_, err = fmt.Fprintf(out, "Codex credential storage %s\n", status.Mode)
	}
	return err
}
