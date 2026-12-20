package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"zss.local/zai/internal/manager"
)

const importUsage = "import codex <profile> [--home <dir> | --file <auth.json>] [--activate] [--json]"
const installationImportUsage = "import codex --installation-ids [--json]"

var errImportUsage = errors.New("usage: zai " + importUsage)

func (c codexCommands) importInstallationIDs(ctx context.Context, args []string, out io.Writer) error {
	args, asJSON := splitJSON(args)
	if len(args) != 1 || args[0] != "--installation-ids" {
		return errors.New("usage: zai " + installationImportUsage)
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	m, err := manager.New(root, c.adapter)
	if err != nil {
		return err
	}
	defer m.Close()
	result, err := m.ImportInstallationIDs(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	_, err = fmt.Fprintf(out, "Installation IDs imported: %d. Already saved: %d. Skipped: %d.\n",
		result.Imported, result.AlreadySaved, result.Skipped)
	return err
}

type importOptions struct {
	home, file string
	jsonOutput bool
	activate   bool
}

func parseImportOptions(args []string) (importOptions, error) {
	var options importOptions
	args, options.jsonOutput = splitJSON(args)
	if len(args) > 0 && args[len(args)-1] == "--activate" {
		options.activate = true
		args = args[:len(args)-1]
	}
	if len(args) == 0 {
		return options, nil
	}
	if len(args) != 2 || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return options, errImportUsage
	}
	switch args[0] {
	case "--home":
		options.home = args[1]
	case "--file":
		options.file = args[1]
	default:
		return options, errImportUsage
	}
	return options, nil
}

func importProfile(ctx context.Context, m *manager.Manager, name string, options importOptions, out io.Writer) error {
	var account manager.Profile
	var err error
	if options.file != "" {
		account, err = m.ImportFile(ctx, name, options.file)
	} else {
		account, err = m.ImportHome(ctx, name, options.home)
	}
	if err != nil {
		return err
	}
	if options.activate {
		account, err = m.ActivateSavedProfileByID(ctx, account.ID)
		if err != nil {
			return fmt.Errorf("profile imported, activation failed: %w", err)
		}
	}
	if options.jsonOutput {
		return writeAccount(out, account)
	}
	_, err = fmt.Fprintf(out, "Imported Codex profile %s\n", account.Name)
	return err
}
