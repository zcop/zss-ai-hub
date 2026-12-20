package codex

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"zss.local/zai/internal/manager/provider"
)

// NativeBashCommand identifies administrative commands without reinterpreting
// option values as subcommands. An explicit -- ends option processing.
func (Adapter) NativeBashCommand(args []string) bool {
	seenCommand := false
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; arg {
		case "--":
			return false
		case "--help", "-h", "--version", "-V":
			return true
		case "-c", "--config", "--enable", "--disable", "--remote", "--remote-auth-token-env",
			"--env", "-i", "--image", "-m", "--model", "--local-provider", "-p", "--profile",
			"-s", "--sandbox", "-C", "--cd", "--add-dir", "-a", "--ask-for-approval",
			"-o", "--output-last-message", "--output-schema", "--color":
			i++
		default:
			if seenCommand || strings.HasPrefix(arg, "-") {
				continue
			}
			seenCommand = true
			switch arg {
			case "login", "logout", "mcp", "plugin", "app-server", "remote-control", "completion",
				"update", "doctor", "sandbox", "debug", "queue", "archive", "delete", "migrate-rollouts",
				"migrate-nfs-db", "unarchive", "exec-server", "features", "help":
				return true
			}
		}
	}
	return false
}

// LaunchNative preserves the caller's cwd, original arguments, standard
// streams and native authentication, just like invoking command codex.
func (Adapter) LaunchNative(ctx context.Context, args []string, t provider.Terminal) error {
	cmd, err := command(ctx, args...)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = t.In, t.Out, t.Err
	return cmd.Run()
}

var (
	errBashRelayOptions = errors.New("unsupported Codex options for the relay, use command codex for a direct launch")
	reasoningOption     = regexp.MustCompile(`^model_reasoning_effort=(none|minimal|low|medium|high|xhigh)$`)
)

// Keep prompts and paths as argv entries. Only known options with fixed
// arity may accompany an attachment. In particular a profile, arbitrary
// config key, remote URL or different provider must never take precedence.
func bashRelayArgs(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--":
			return append(out, args[i:]...), nil
		case "--no-daemon":
			continue // Always supplied once by launchRelay.
		case "--last", "--all", "--include-non-interactive", "--search", "--no-alt-screen",
			"--json", "--ephemeral", "--skip-git-repo-check", "--strict-config", "--worktree",
			"--subagents", "--no-subagents", "--uncommitted", "-":
			out = append(out, arg)
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			out = append(out, arg)
			continue
		}
		name, value, inline := strings.Cut(arg, "=")
		switch name {
		case "-m", "--model", "-i", "--image", "-C", "--cd", "--add-dir", "-s", "--sandbox",
			"-a", "--ask-for-approval", "--output-schema", "-o", "--output-last-message",
			"--color", "--title", "--commit", "--base", "-c", "--config":
		default:
			return nil, errBashRelayOptions
		}
		out = append(out, arg)
		if !inline {
			i++
			if i == len(args) || strings.HasPrefix(args[i], "-") {
				return nil, errBashRelayOptions
			}
			value = args[i]
			out = append(out, value)
		}
		if (name == "--model" || name == "-m") && !relayModel.MatchString(value) ||
			(name == "--config" || name == "-c") && !reasoningOption.MatchString(value) {
			return nil, errBashRelayOptions
		}
	}
	return out, nil
}

func (a Adapter) LaunchBashRelay(ctx context.Context, home, address, certFile, token string, args []string, t provider.Terminal) error {
	if a.NativeBashCommand(args) {
		return errBashRelayOptions
	}
	options, err := bashRelayArgs(args)
	if err != nil {
		return err
	}
	return a.launchRelay(ctx, home, address, certFile, token, options, t)
}
