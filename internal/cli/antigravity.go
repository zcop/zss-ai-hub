package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/antigravity/worker"
	agyrelay "zss.local/zai/internal/relay/antigravity"
)

type agyCommands struct{ adapter antigravity.Adapter }

func (c agyCommands) openManager() (*manager.Manager, error) {
	root, err := managerRoot()
	if err != nil {
		return nil, err
	}
	return manager.New(root, c.adapter)
}

func (c agyCommands) run(ctx context.Context, command string, args []string, t manager.Terminal) error {
	unsupported := fmt.Errorf("unsupported Antigravity %s command or options, see zai --help", command)
	args, asJSON := splitJSON(args)
	var name, model, id string
	var noBrowser bool
	if len(args) > 0 {
		name = args[0]
	}
	switch command {
	case "models":
		return modelCommand(ctx, c, args, t.Out, asJSON)
	case "whoami":
		if len(args) > 1 || strings.HasPrefix(name, "-") {
			return unsupported
		}
	case "status":
		if len(args) != 2 || name != "--check" || args[1] == "" || strings.HasPrefix(args[1], "-") {
			return unsupported
		}
	case "usage":
		if len(args) >= 2 && args[1] == "--interval" {
			return editProfile(ctx, c, command, args, t.Out, asJSON)
		}
		switch name {
		case "--due", "--active":
			if len(args) != 1 {
				return unsupported
			}
		case "--cached":
			if len(args) > 2 || len(args) == 2 && strings.HasPrefix(args[1], "-") {
				return unsupported
			}
		default:
			if strings.HasPrefix(name, "-") || len(args) > 1 {
				return unsupported
			}
		}
	case "login", "relogin":
		if name == "" || strings.HasPrefix(name, "-") {
			return unsupported
		}
		for _, flag := range args[1:] {
			switch {
			case flag == "--no-browser" && !noBrowser:
				noBrowser = true
			case flag == "--share-history" && command == "login" && !c.adapter.SharedHistory:
				c.adapter.SharedHistory = true
			default:
				return unsupported
			}
		}
	case "import":
		if len(args) == 4 && args[3] == "--share-history" {
			c.adapter.SharedHistory = true
			args = args[:3]
		}
		if len(args) != 3 || args[1] != "--home" || args[2] == "" {
			return unsupported
		}
	case "switch":
		switch name {
		case "--policy":
		case "--next":
			return switchNextCommand(ctx, c, c.adapter.Families(), args[1:], t.Out, asJSON)
		case "--preview", "--history":
			if len(args) != 1 {
				return unsupported
			}
		default:
			if len(args) != 1 || strings.HasPrefix(name, "-") {
				return unsupported
			}
		}
	case "enable", "disable", "rename", "remove", "restore":
		return editProfile(ctx, c, command, args, t.Out, asJSON)
	case "launch":
		if name != "--relay" || asJSON || len(args)%2 == 0 || t.In == nil {
			return unsupported
		}
		for i := 1; i < len(args); i += 2 {
			v := args[i+1]
			switch {
			case args[i] == "--conversation" && id == "" && worker.ValidID(v):
				id = v
			case args[i] == "--model" && model == "" && v != "" && !strings.HasPrefix(v, "-"):
				model = v
			default:
				return unsupported
			}
		}
	default:
		return unsupported
	}
	m, err := c.openManager()
	if err != nil {
		return err
	}
	defer m.Close()
	var p manager.Profile
	switch command {
	case "status":
		return checkUsage(ctx, m, args[1], t.Out, asJSON, false)
	case "whoami":
		return showIdentity(ctx, m, name, t.Out, asJSON)
	case "usage":
		switch name {
		case "--cached":
			target := ""
			if len(args) == 2 {
				target = args[1]
			}
			return printCachedUsage(ctx, m, target, t.Out, asJSON)
		case "--due":
			return printDue(ctx, m, t.Out, asJSON)
		case "--active":
			p, err = m.RefreshSelectedUsage(ctx, "", false)
			if err != nil {
				return err
			}
			if asJSON {
				return writeAccount(t.Out, p)
			}
			return printUsage(t.Out, p)
		default:
			return showUsage(ctx, m, name, t.Out, asJSON)
		}
	case "login", "relogin":
		terminal := t
		if asJSON {
			terminal.Out = terminal.Err
		}
		if command == "login" {
			p, err = m.LoginProfile(ctx, name, noBrowser, terminal)
		} else {
			p, err = m.ReloginProfile(ctx, name, noBrowser, terminal)
		}
	case "launch":
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		return agyrelay.Serve(ctx, m, dir, model, id, t.In, t.Out)
	case "switch":
		if name == "--history" {
			return switchHistory(ctx, m, t.Out, asJSON)
		}
		switch name {
		case "--policy":
			return switchPolicy(ctx, m, args[1:], t.Out, asJSON, true)
		case "--preview":
			if asJSON {
				return switchPreview(ctx, m, t.Out, true)
			}
			preview, e := m.PreviewSwitch(ctx)
			if e != nil {
				return e
			}
			_, err = fmt.Fprintf(t.Out, "AGY active %s   Next %s   %s\n", displayName(preview.Active), displayName(preview.Candidate), preview.Reason)
			return err
		default:
			p, err = m.SwitchProfile(ctx, name, manager.SwitchOptions{})
		}
	case "import":
		p, err = m.ImportHome(ctx, name, args[2])
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeAccount(t.Out, p)
	}
	_, err = fmt.Fprintf(t.Out, "%s\t%s\t%s\n", p.Provider, p.Name, accountLabel(p))
	return err
}
