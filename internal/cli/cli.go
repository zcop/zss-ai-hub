package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"zss.local/zai/internal/diagnostics"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/executable"
	"zss.local/zai/internal/relay"
	"zss.local/zai/internal/ui/tui"
)

const help = `Z AI Hub by ZSS

Usage: zai [command]

  zai                                   Open the dashboard in a Linux, macOS, or Windows terminal

  --version                             Show the ZAI version
  init [--json]                         Initialize the catalog and first-run shell integration
  dashboard                             Manage Codex and AGY profiles in a terminal
  doctor [--fix] [--report] [--json]    Check the installation, PATH and shell integration
      --fix repairs managed Bash/Zsh entries and creates a missing default Codex home.
      Existing startup files are backed up first. Open a new terminal after repairs.
  providers [--json]                    List providers
  providers --paths|--detect [--json]   Show saved paths or verify installed CLIs
  providers codex|agy --path FILE|--auto [--json]
      Verify a provider executable or return to automatic discovery.
  accounts [codex|agy] [--check | --removed] [--json]
      Show cached profiles, recheck local files, or list recoverable profiles.
  accounts --dashboard --json           Read the dashboard in one cached snapshot
      Use @<id> instead of an existing profile name to follow it across renames.
      Switching or launching by ID requires a fresh, ready profile.
  enable|disable <codex|agy> <profile|@id> --priority [--json]
      Prefer marked profiles at the next switch. The current strategy ranks
      eligible marked profiles first, then falls back to other standbys.
  login agy [profile] [--no-browser] [--share-history] [--json]
  relogin agy <profile|@id> [--no-browser] [--json]
  import agy <profile> --home <saved/.gemini> [--share-history] [--json]
      --share-history gives this worker read/write access to your real AGY chats.
  whoami agy [profile|@id] [--json]
  models agy [profile|@id] [--refresh] [--json]
  status agy --check <profile|@id> [--json]    Check usage without switching
  usage agy <profile|@id> --interval <duration|default> [--json]
  usage agy [profile|@id|--active|--due] [--json]
  usage agy --cached [profile|@id] [--json]
  usage agy <profile|@id> --record [--short-remaining <percent>]
             [--weekly-remaining <percent>] [--json]
      Record profile-level estimates for reports only. Family quotas and switching stay unchanged.
      --short-status and --weekly-status accept known or unknown.
      --short-reset and --weekly-reset accept an RFC3339 time or none.
  switch agy <profile|@id>|--preview|--evaluate [--json]
      --evaluate applies the saved policy once using cached usage.
  switch agy --history [--limit 1..1000] [--json]
  switch agy --policy [--mode manual|auto] [--strategy flat|smart|round-robin]
             [--threshold PERCENT] [--other-threshold PERCENT] [--quota on|off]
             [--fallback strict-family|same-family-first|same-account-first]
             [--pools <id,id...>|none] [--match any|all]
             [--pool-threshold <percent>] [--max-age <seconds>]
             [--failures COUNT] [--invalid-auth on|off] [--json]
      flat follows the profile list. smart equalizes weekly quota. round-robin is an alias for flat.
      --pools none follows the selected family (Gemini --threshold, Claude/GPT --other-threshold).
      --pools gemini or --pools other watches one family. --pools gemini,other watches both.
      --threshold sets the active limit. --pool-threshold overrides it. With --match any (default),
      either low pool triggers a switch and the standby needs both ready. --match all waits for both.
      Low means 5h or weekly quota at or below the threshold.
      At 0%, only a confirmed quota rejection triggers quota failover.
  switch agy --next [@id] [--family gemini|other] [--json]
      Without --family, use the selected family. The initial family is gemini.
  switch agy --failure-binding [--json]
  switch agy --report-failure quota|auth --binding <token>
             [--family gemini|other] [--for <duration>] [--json]
      Get the binding before an external AGY request. Report a rejection against that activation.
      Quota holds affect one family. Authentication failures affect the whole profile.
  switch agy --route gemini|other [--fallback strict-family|same-family-first|same-account-first]
             [--apply] [--json]
      Preview a cached route. --apply can switch the profile for the next turn in auto mode.
      The caller chooses a model in the returned family. Other covers Claude and GPT.
  rename agy <profile|@id> <new> [--json]
  enable agy <profile|@id> [--clear-hold [--family gemini|other]] [--json]
  disable agy <profile|@id> [--for <duration> [--family gemini|other]] [--json]
  remove|restore agy <profile|@id> [--json]
  launch agy --relay [--conversation UUID] [--session UUID] [--model NAME] [--stream]
      Native worker. Reads stream-json user events from stdin.
      Add --stream to forward live text, tool activity and structured decisions.
      A session enables crash-safe turn tracking. Each ordinary user event must include a UUID request_id.
      For reporting failures, --model gemini-* identifies the Gemini quota family.
      --model claude-* and --model gpt-* use other. The model never changes the saved policy.
      A family hold requires a recognized model. Resume across profiles requires shared history.
      Send //zai help as a user message for local relay commands. Use //zai acknowledge after an uncertain turn.
  _agy [--model NAME] [--conversation UUID] [--cd DIRECTORY] [-p PROMPT]
      Compatibility terminal bridge for scripted callers. Installed AGY shell
      integration uses the native AGY frontend through ZAI's local gateway.
      -p/--print runs one routed turn and exits. Use --conversation UUID for resume.
  login codex <profile> [--device-auth | --with-api-key] [--activate] [--json]
  relogin codex <profile|@id> [--device-auth] [--activate] [--json]
      Browser sign-in supports automatic or pasted callbacks on Linux/macOS.
      Supply API keys only through redirected standard input.
  ` + importUsage + `
      Import the current login before switching away from it.
      --home links another login by reference. --file copies a backup.
  import codex --manager <root> [--policy] [--apply] [--json]
      Preview migration from codex-cli-manager. Only --apply saves changes.
  ` + installationImportUsage + `
      Save missing installation IDs from registered Codex profile homes.
  models codex [profile] [--refresh] [--json]
      List visible models for the selected or active profile. --refresh checks again.
  whoami codex [profile] [--json]        Show identity and plan for the selected or active profile
  rename codex <profile> <new> [--json]
  remove|restore codex <profile> [--json]
  enable codex <profile> [--clear-hold [--family codex|review] | --clear-bad] [--json]
      --clear-hold only lifts a temporary hold. Disabled profiles stay disabled.
  disable codex <profile> [--for 30m [--family codex|review]] [--json]
  usage codex [profile] [--json]        Check one profile or all eligible profiles
  usage codex --active [--app-server] [--json]
      Check the active profile. --app-server also accepts an explicit profile.
  usage codex --cached [profile|@id] [--json]
      Show saved quota, check health and pool rules for the active or selected profile.
  usage codex --due [--json]            Check at most one due profile
  usage codex --start-weekly [--json]   Ping full profiles with a moving weekly reset
  usage codex <profile|@id> --interval <duration|default> [--json]
      Set this profile's monitor interval. Minimum 1m, default 30m.
  usage codex <profile|@id> --record [--short-remaining <percent>]
                [--weekly-remaining <percent>] [--json]
      Save external usage for reports. --short-status and --weekly-status accept known or unknown.
      --short-reset and --weekly-reset accept an RFC3339 time or none.
  usage codex <profile|@id> --refill [--credit-id ID --confirm] [--json]
      Inspect reset credits or redeem one explicitly selected credit. --refill alone inspects the active profile.
  switch codex <profile> [--force] [--json]
      Activate a login in the shared Codex home. --force can interrupt running turns.
  switch codex --preview|--history [--json]
  switch codex --next [@id] [--family codex|review] [--force] [--json]
      Switch to the best eligible standby for this quota family. Add @id to require a specific winner.
  ` + switchFailureUsage + `
  switch codex --capture|--ack-restart [--json]
  switch codex --apply-active [--force] [--json]
  switch codex --home [path|default] [--json]
      Show or set the working home. Capture and sign out before moving an installed login.
  switch codex --storage file|keyring [--json]
      Set the native storage of a signed-out working home.
  switch codex --history --limit <count> [--json]
  switch codex --preset manual|balanced|aggressive|custom [--apply] [--json]
      Preview switching settings. The custom preset accepts --threshold and --daemon-policy.
  switch codex --evaluate [--force] [--json]
      Apply the current automatic policy to cached checks.
  switch codex --route codex|review [--fallback strict-family|same-family-first|same-account-first]
                       [--apply [--force]] [--json]
      Find an eligible profile and quota family. --apply allows an automatic switch.
  switch codex --policy [--mode manual|auto] [--strategy flat|smart|round-robin]
                        [--threshold <percent>] [--review-threshold <percent>]
                        [--fallback strict-family|same-family-first|same-account-first]
                        [--proxy-failover strict|profile]
                        [--proxy-fallback kill-switch|direct]
                        [--daemon-policy graceful|restart|ignore]
                        [--quota on|off] [--json]
                        [--failures <count>] [--invalid-auth on|off]
                        [--pools <id,id...>|none] [--match any|all]
                        [--pool-threshold <percent>] [--max-age <seconds>]
      flat uses a sequential profile list; smart equalizes weekly quota;
      round-robin is the legacy alias for flat.
      --quota off pauses quota triggers and keeps saved rules and health triggers.
      With strict (default), a proxied profile needs a proxied standby.
      With profile, the standby uses its own route, which can be direct.
      Both settings enforce each profile's required proxy.
      Proxy fallback kill-switch (default) blocks when a proxy is unavailable.
      Proxy fallback direct explicitly permits a later request to use local networking.
  launch codex [profile] [-- <args>]    Use the active login or activate a named one
      On Linux and macOS, switch and launch use CODEX_HOME or ~/.codex.
      Switching changes auth.json while keeping sessions and settings.
      Auto mode can switch the shared login after a usage check.
  status codex [profile] [--json]       Inspect the profile's Codex daemon
  status codex --active|--switch [--json]
      Read the selected profile or the last switch and recovery state.
  status codex --check [profile] [--json]
      Check live health without switching the active login.
  status codex --credentials [--json]  Inspect configured credential storage and prerequisites
  start monitor [--watch] [--json]      Start scheduled usage checks
  start monitor --watch --foreground [--provider codex|agy] [--once] [--no-rotate] [--poll 1s] [--json]
  stop|status monitor [--json]          Stop or inspect scheduled usage checks
  enable|disable|status auto-start [--json]
      Start both services on dashboard open or an explicit service start.
      Use --if-auto-start=on|off on a single service start to check this setting.
  status features [--json]
  enable|disable features <dashboard|auto-refresh|log-watch|proxy|weekly-start|auto-start>... [--json]
      weekly-start is on by default. Two full quota checks with a moving weekly reset trigger one Codex ping.
  enable|disable|status shell [--json]   Manage the detected Bash or Zsh codex function
  enable|disable|status agy-shell [--json]
      Manage the optional AGY terminal bridge wrapper for the current OS shell.
  status shell --init                   Print the function for this shell
  enable|disable|status bash [--json]    Manage the Bash function explicitly
  enable bash --replace-codex-cli-manager
      Switch the original codex-cli-manager Bash function to ZAI.
  status bash --init                    Print the function for this shell
  start|stop|restart|status daemon [profile] [--json]
      Control the standalone Codex daemon. Add --force to stop or restart a busy daemon.
  status daemon --threads [profile] [--json]
      Inspect aggregate loaded and active thread counts.
  ` + relayUsage + `
  ` + proxyUsage + `
  proxy [--help] [--json]             Configure outbound routing for Codex profiles
`

func Run(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) int {
	terminal := manager.Terminal{In: in, Out: out, Err: stderr}
	if len(args) == 0 && tui.Interactive(terminal) {
		args = []string{"dashboard"}
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, help)
		return 0
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(out, diagnostics.Version)
		return 0
	}
	err := run(ctx, args[0], args[1:], terminal)
	if err == nil {
		return 0
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		fmt.Fprintln(stderr, "zai: interrupted")
		return 130
	}
	var child *exec.ExitError
	if errors.As(err, &child) && child.ExitCode() > 0 {
		fmt.Fprintf(stderr, "zai: Codex exited with status %d\n", child.ExitCode())
		return child.ExitCode()
	}
	fmt.Fprintf(stderr, "zai: %v\n", err)
	return 1
}

// The JSON flag may precede or follow a command's other option.
func splitJSON(args []string) ([]string, bool) {
	if len(args) > 0 && args[0] == "--json" {
		return args[1:], true
	}
	if len(args) > 0 && args[len(args)-1] == "--json" {
		return args[:len(args)-1], true
	}
	return args, false
}

func run(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	if command == "enable" || command == "disable" || command == "status" {
		if normalized, asJSON := splitJSON(args); len(normalized) > 0 {
			switch normalized[0] {
			case "auto-start":
				return autoStartCommand(ctx, command, normalized[1:], terminal.Out, asJSON)
			case "features":
				return featureCommand(ctx, command, normalized[1:], terminal.Out, asJSON)
			case "bash", "shell":
				return shellCommand(ctx, command, args, terminal)
			case "agy-shell":
				return agyShellCommand(ctx, command, args, terminal)
			case "proxy":
				return proxyCommand(ctx, command, args, terminal.Out)
			}
		}
	}
	switch command {
	case "proxy":
		return outboundProxyCommand(ctx, args, terminal)
	case "init":
		args, asJSON := splitJSON(args)
		if len(args) != 0 {
			return errors.New("usage: zai init [--json]")
		}
		m, err := codexManager()
		if err != nil {
			return err
		}
		defer m.Close()
		paths, err := m.DetectProviders(ctx)
		if err != nil {
			return err
		}
		notice := setupShellOnStart(ctx, m)
		if asJSON {
			return json.NewEncoder(terminal.Out).Encode(struct {
				Initialized   bool                       `json:"initialized"`
				ShellNotice   string                     `json:"shell_notice,omitempty"`
				ProviderPaths map[string]executable.Tool `json:"provider_paths"`
			}{true, notice, paths})
		}
		_, err = fmt.Fprintln(terminal.Out, "ZAI catalog initialized.")
		if err == nil && notice != "" {
			_, err = fmt.Fprintln(terminal.Out, notice)
		}
		return err
	case "_codex":
		return bashLaunch(ctx, args, terminal)
	case "_agy":
		return agyTerminalLaunch(ctx, args, terminal)
	case "_agy-native":
		return agyNativeLaunch(ctx, args, terminal)
	case "restart":
		return daemonCommand(ctx, command, args, terminal.Out)
	case relay.ChildCommand:
		return relayCommand(ctx, command, args, terminal)
	case "dashboard":
		if len(args) != 0 {
			return errors.New("usage: zai dashboard")
		}
		if !tui.Interactive(terminal) {
			return tui.ErrTTY
		}
		m, err := codexManager()
		if err != nil {
			return err
		}
		defer m.Close()
		features, err := m.Features(ctx)
		if err != nil {
			return err
		}
		if !features.Dashboard {
			return errors.New("enable the dashboard with zai enable features dashboard")
		}
		paths, err := m.DetectProviders(ctx)
		if err != nil {
			return err
		}
		notice := setupShellOnStart(ctx, m)
		if paths[executable.Codex].Path == "" {
			notice = "Codex missing. Set its path in F5 > Providers."
		}
		return tui.RunWithNotice(ctx, m, terminal, notice)
	case "doctor":
		return doctorCommand(ctx, args, terminal.Out)
	case "providers":
		args, jsonOutput := splitJSON(args)
		if len(args) != 0 {
			return providerPathsCommand(ctx, args, terminal.Out, jsonOutput)
		}
		return listProviders(terminal.Out, jsonOutput)
	case monitor.ChildCommand, "start", "stop", "status":
		if normalized, _ := splitJSON(args); command != monitor.ChildCommand && len(normalized) > 0 {
			switch normalized[0] {
			case "relay":
				return relayCommand(ctx, command, args, terminal)
			case "proxy":
				return proxyCommand(ctx, command, args, terminal.Out)
			case "daemon":
				return daemonCommand(ctx, command, args, terminal.Out)
			case "monitor":
				return monitorCommand(ctx, command, args, terminal.Out)
			}
			if command == "status" {
				if args[0] == "--json" {
					args = append(normalized, "--json")
				}
				return providerCommand(ctx, command, args, terminal)
			}
		}
		return monitorCommand(ctx, command, args, terminal.Out)
	case "accounts":
		args, jsonOutput := splitJSON(args)
		if len(args) == 1 && args[0] == "--dashboard" {
			if !jsonOutput {
				return errors.New("usage: zai accounts --dashboard --json")
			}
			return dashboardJSON(ctx, terminal.Out)
		}
		id := "codex"
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			id, args = args[0], args[1:]
		}
		if len(args) > 1 || len(args) == 1 && args[0] != "--check" && args[0] != "--removed" {
			return errors.New("usage: zai accounts [codex|agy] [--check | --removed] [--json] or zai accounts --dashboard --json")
		}
		mode := ""
		if len(args) == 1 {
			mode = args[0]
		}
		return listAccounts(ctx, id, terminal.Out, mode, jsonOutput)
	case "login", "relogin":
		return signInCommand(ctx, command, args, terminal)
	case "enable", "disable", "rename", "remove", "restore", "whoami", "switch", "usage", "models",
		"launch", "import":
		return providerCommand(ctx, command, args, terminal)
	default:
		return errors.New("unknown command; run zai --help")
	}
}
