package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"zss.local/zai/internal/manager"
)

func (c codexCommands) runProfileCommand(ctx context.Context, command, name string, args []string, terminal manager.Terminal) error {
	var options importOptions
	var activate, signInJSON bool
	switch command {
	case "login", "relogin":
		args, signInJSON = splitJSON(args)
		flags := make([]string, 0, len(args))
		for _, arg := range args {
			if arg == "--activate" && !activate {
				activate = true
			} else {
				flags = append(flags, arg)
			}
		}
		args = flags
		if len(args) > 1 || len(args) == 1 && args[0] != "--device-auth" &&
			(command != "login" || args[0] != "--with-api-key") {
			return fmt.Errorf("invalid %s options, see zai --help", command)
		}
	case "launch":
		if len(args) > 0 {
			if args[0] != "--" {
				return errors.New("pass Codex arguments after --")
			}
			args = args[1:]
		}
	case "import":
		var err error
		options, err = parseImportOptions(args)
		if err != nil {
			return err
		}
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	switch command {
	case "login", "relogin":
		output := terminal.Out
		if signInJSON {
			terminal.Out = terminal.Err
			if terminal.Out == nil {
				terminal.Out = io.Discard
			}
		}
		return signInProfile(ctx, m, command, name, args, terminal, output, activate, signInJSON)
	case "import":
		return importProfile(ctx, m, name, options, terminal.Out)
	default:
		return m.Launch(ctx, name, args, terminal)
	}
}

func signInProfile(ctx context.Context, m *manager.Manager, command, name string, flags []string, terminal manager.Terminal, out io.Writer, activate, asJSON bool) error {
	var p manager.Profile
	var err error
	action := "Saved"
	device := slices.Contains(flags, "--device-auth")
	switch {
	case command == "relogin":
		action = "Renewed"
		p, err = m.ReloginProfile(ctx, name, device, terminal)
	case slices.Contains(flags, "--with-api-key"):
		p, err = m.LoginAPIKeyProfile(ctx, name, terminal.In)
	default:
		p, err = m.LoginProfile(ctx, name, device, terminal)
	}
	if err != nil {
		return err
	}
	if activate {
		action = "Activated"
		p, err = m.ActivateSavedProfileByID(ctx, p.ID)
		if err != nil {
			return fmt.Errorf("profile saved, activation failed: %w", err)
		}
	}
	if asJSON {
		return writeAccount(out, p)
	}
	_, err = fmt.Fprintf(out, "%s Codex profile %s\n", action, p.Name)
	return err
}

func writeAccount(out io.Writer, account manager.Profile) error {
	return json.NewEncoder(out).Encode(struct {
		Account manager.Profile `json:"account"`
	}{account})
}

func listAccounts(ctx context.Context, id string, out io.Writer, mode string, jsonOutput bool) error {
	c, err := commandsFor(id)
	if err != nil {
		return err
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()

	var accounts []manager.Profile
	if mode == "--removed" {
		accounts, err = m.RemovedAccounts()
	} else if mode == "--check" {
		accounts, err = m.CheckAccounts(ctx)
	} else {
		accounts, err = m.Accounts()
	}
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(out).Encode(struct {
			Accounts []manager.Profile `json:"accounts"`
		}{accounts})
	}
	for _, account := range accounts {
		status := accountLabel(account)
		if account.Priority {
			status += " [Priority]"
		}
		if _, err := fmt.Fprintf(out, "%s\t%s\t%s\n", account.Provider, account.Name, status); err != nil {
			return err
		}
	}
	return nil
}
