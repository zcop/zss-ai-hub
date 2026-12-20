package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
	"zss.local/zai/internal/relay"
	"zss.local/zai/internal/services"
)

const proxyUsage = `start proxy [--foreground] [--json]
  stop|status proxy [--json]           Control the linked HTTP proxy for compatible older Codex clients.
  status proxy --check [--json]        Check local Codex compatibility.
  enable|disable proxy [--preview] [--json]
      Link or unlink the working Codex configuration.`

func proxyCommand(ctx context.Context, command string, args []string, out io.Writer) error {
	args, asJSON := splitJSON(args)
	var flag string
	if len(args) == 2 {
		flag = args[1]
	}
	if len(args) == 0 || len(args) > 2 || args[0] != "proxy" ||
		len(args) == 2 && (flag == "" || flag != "--preview" && flag != "--foreground" && flag != "--check") {
		return errors.New("use zai --help for linked proxy commands")
	}
	if flag == "--preview" && command != "enable" && command != "disable" ||
		flag == "--foreground" && (command != "start" || asJSON) || flag == "--check" && command != "status" {
		return errors.New("invalid linked proxy option")
	}
	adapter := codex.Adapter{}
	if flag == "--check" {
		if err := adapter.CheckLegacyProxy(ctx); err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(out).Encode(struct {
				Compatible bool `json:"compatible"`
			}{true})
		}
		_, err := fmt.Fprintln(out, "Codex supports the legacy loopback HTTP proxy.")
		return err
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	home, err := manager.ReadWorkingHome(root, adapter)
	if err != nil {
		return err
	}
	switch command {
	case "enable", "disable":
		enable := command == "enable"
		var result codex.ProxyLinkResult
		if flag == "--preview" {
			result, err = services.PreviewLegacyProxyLink(ctx, root, home, enable)
		} else {
			m, openErr := codexManager()
			if openErr != nil {
				return openErr
			}
			defer m.Close()
			result, err = services.SetLegacyProxyLink(ctx, m, enable)
		}
		if err != nil && !result.Changed {
			return err
		}
		if asJSON {
			return errors.Join(err, json.NewEncoder(out).Encode(result))
		}
		_, writeErr := fmt.Fprintf(out, "Proxy linked %t\tWould change %t\tChanged %t\n", result.Linked, result.WouldChange, result.Changed)
		return errors.Join(err, writeErr)
	case "start":
		m, err := codexManager()
		if err != nil {
			return err
		}
		defer m.Close()
		if err := services.CheckLegacyProxyStart(ctx, m); err != nil {
			return err
		}
		if flag == "--foreground" {
			endpoint, err := relay.PrepareProxy(ctx, root)
			if err != nil {
				return err
			}
			provider, err := codex.LegacyProxyAdapter(endpoint)
			if err != nil {
				return err
			}
			proxyManager, err := openCodexManager(root, provider)
			if err != nil {
				return err
			}
			defer proxyManager.Close()
			return relay.ServeProxyForeground(ctx, proxyManager, provider)
		}
		state, err := relay.StartProxy(ctx, root, home)
		return writeProxyStatus(adapter, home, state, err, out, asJSON)
	case "stop":
		state, err := relay.StopProxy(ctx, root)
		return writeProxyStatus(adapter, home, state, err, out, asJSON)
	case "status":
		state, err := relay.Status(root)
		return writeProxyStatus(adapter, home, state, err, out, asJSON)
	default:
		return errors.New("invalid linked proxy command")
	}
}

func writeProxyStatus(adapter codex.Adapter, home string, state relay.State, err error, out io.Writer, asJSON bool) error {
	if !state.Proxy && state.Status != "" {
		state = relay.State{Status: "stopped"}
	}
	linked, checkErr := adapter.LinkedLegacyProxy(home)
	err = errors.Join(err, checkErr)
	if asJSON {
		return errors.Join(err, json.NewEncoder(out).Encode(struct {
			relay.State
			Linked bool `json:"linked"`
		}{state, linked}))
	}
	_, writeErr := fmt.Fprintf(out, "Linked HTTP proxy %s\tConfig linked %t\t%d in progress\n", state.Status, linked, state.ActiveRequests)
	return errors.Join(err, writeErr)
}
