package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
	"zss.local/zai/internal/services"
)

const relayUsage = `start relay [--monitor] [--json]      Start HTTPS relay, optionally with monitor
  stop|status relay [--json]            Stop or inspect the HTTPS relay
  status relay --check|--check-live [--json]
      Check local Codex and HTTPS compatibility. --check-live also checks the
      selected workspace and can renew credentials without making a model request.
  launch codex --relay [-- [--model MODEL] [resume|fork [SESSION_ID|--last]]]
      Attach to a background relay or run a temporary HTTPS relay until Codex exits.
      In an attached Codex window, type //zai help for local commands.`

func relayRunning(root string) (bool, error) { return relay.Running(root) }

func relayCommand(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	var asJSON bool
	if command != "launch" && command != relay.ChildCommand {
		args, asJSON = splitJSON(args)
	}
	if command == "status" && len(args) == 2 && args[0] == "relay" &&
		(args[1] == "--check" || args[1] == "--check-live") {
		return relayCheckCommand(ctx, terminal, asJSON, args[1] == "--check-live")
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	adapter := codex.Adapter{}
	switch command {
	case relay.ChildCommand:
		if len(args) == 1 && args[0] == "--proxy" {
			endpoint, err := relay.ProxyURL(root)
			if err != nil {
				return err
			}
			adapter, err := codex.LegacyProxyAdapter(endpoint)
			if err != nil {
				return err
			}
			m, err := openCodexManager(root, adapter)
			if err != nil {
				return err
			}
			defer m.Close()
			return relay.RunProxy(ctx, m, adapter)
		}
		if len(args) != 0 {
			return errors.New("use zai start relay")
		}
		m, err := codexManager()
		if err != nil {
			return err
		}
		defer m.Close()
		return relay.Run(ctx, m, adapter)
	case "launch":
		catalog, err := manager.PreviewCatalog(root, adapter)
		if err != nil {
			return err
		}
		features, err := catalog.Features(ctx)
		catalog.Close()
		if err != nil {
			return err
		}
		if !features.Proxy {
			return errors.New("enable the relay with zai enable features proxy")
		}
		if len(args) > 0 {
			if args[0] != "--" {
				return errors.New("pass relay launch arguments after --")
			}
			args = args[1:]
		}
		if err := adapter.CheckRelayArgs(args); err != nil {
			return err
		}
		home, err := manager.ReadWorkingHome(root, adapter)
		if err != nil {
			return err
		}
		if linked, err := adapter.LinkedLegacyProxy(home); err == nil && linked {
			return errors.New("unlink the legacy proxy with zai disable proxy before launching the HTTPS relay")
		}
		launch := func(ctx context.Context, address, certFile, token string) error {
			return adapter.LaunchRelay(ctx, home, address, certFile, token, args, terminal)
		}
		err = relay.Launch(ctx, root, launch)
		if !errors.Is(err, relay.ErrStopped) {
			return err
		}
		m, err := codexManager()
		if err != nil {
			return err
		}
		defer m.Close()
		profiles, err := m.Accounts()
		if err != nil {
			return err
		}
		for _, p := range profiles {
			if p.Active && p.Enabled && p.AuthMode == "chatgpt" {
				return relay.LaunchTemporary(ctx, m, adapter, launch)
			}
		}
		return errors.New("select a saved ChatGPT profile before launching the relay")
	}
	if command == "start" {
		return startServices(ctx, args, terminal.Out, asJSON)
	}
	if len(args) != 1 || args[0] != "relay" {
		return errors.New("usage: zai stop|status relay [--json]")
	}
	var state relay.State
	switch command {
	case "status":
		state, err = relay.Status(root)
	case "stop":
		state, err = relay.Stop(ctx, root)
	default:
		return errors.New("invalid relay command")
	}
	if err != nil {
		return err
	}
	return writeServices(terminal.Out, services.State{Relay: state}, asJSON)
}

func relayCheckCommand(ctx context.Context, terminal manager.Terminal, asJSON, live bool) error {
	adapter := codex.Adapter{}
	if err := relay.Check(ctx, adapter.CheckRelayProvider); err != nil {
		return err
	}
	if live {
		m, err := codexManager()
		if err != nil {
			return err
		}
		defer m.Close()
		if _, err := m.RelayGrant(ctx); err != nil {
			return err
		}
	}
	if asJSON {
		return json.NewEncoder(terminal.Out).Encode(struct {
			Provider          string `json:"provider"`
			Transport         string `json:"transport"`
			Compatible        bool   `json:"compatible"`
			Live              bool   `json:"live_test"`
			WorkspaceVerified bool   `json:"workspace_verified"`
			ModelRequest      bool   `json:"model_request"`
		}{"zai", "https_sse", true, live, live, false})
	}
	message := "Codex accepted the relay provider. Local HTTPS and unauthenticated request rejection passed."
	if live {
		message += " Selected ChatGPT workspace routing verified."
	}
	_, err := fmt.Fprintln(terminal.Out, message)
	return err
}
