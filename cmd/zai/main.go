package main

import (
	"context"
	"os"
	"os/signal"
	"slices"

	"zss.local/zai/internal/cli"
	"zss.local/zai/internal/diagnostics"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	var command string
	// Polling a cached dashboard should not evict operator actions from
	// the diagnostic log. A migration preview must also leave ZAI_HOME
	// untouched, even when it mistakenly points into the source tree.
	if len(os.Args) > 1 && !quietRead(os.Args[1:]) {
		command = os.Args[1]
	}
	code := diagnostics.Run(command, os.Stderr, func() int {
		return cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	})
	stop()
	os.Exit(code)
}

func quietRead(args []string) bool {
	if len(args) >= 3 && args[0] == "usage" && args[1] == "codex" {
		flags := args[2:]
		if flags[0] == "--json" {
			flags = flags[1:]
		}
		if len(flags) > 0 && flags[0] == "--cached" {
			return true
		}
	}
	if len(args) >= 3 && args[0] == "status" && args[1] == "codex" && slices.ContainsFunc(args[2:], func(flag string) bool {
		return flag == "--active" || flag == "--switch" || flag == "--credentials"
	}) {
		return true
	}
	if len(args) >= 2 && args[0] == "status" && (args[1] == "features" ||
		args[1] == "--json" && len(args) == 3 && args[2] == "features") {
		return true
	}
	if len(args) >= 3 && (args[0] == "enable" || args[0] == "disable") && slices.Contains(args[1:], "proxy") &&
		slices.Contains(args[1:], "--preview") {
		return true
	}
	if len(args) >= 4 && args[0] == "switch" && args[1] == "codex" && !slices.Contains(args[2:], "--apply") {
		flags := args[2:]
		if flags[0] == "--json" {
			flags = flags[1:]
		}
		if flags[0] == "--preset" || flags[0] == "--route" {
			return true
		}
	}
	if len(args) > 0 && args[0] == "status" {
		// A local relay preflight does not need the user's manager root.
		relayArgs := args[1:]
		if len(relayArgs) == 3 {
			switch {
			case relayArgs[0] == "--json":
				relayArgs = relayArgs[1:]
			case relayArgs[2] == "--json":
				relayArgs = relayArgs[:2]
			}
		}
		if slices.Equal(relayArgs, []string{"relay", "--check"}) {
			return true
		}
	}
	return len(args) > 0 && (args[0] == "_codex" || args[0] == "_agy") ||
		slices.Equal(args, []string{"proxy", "overview", "--json"}) ||
		len(args) == 3 && args[0] == "accounts" &&
			(args[1] == "--dashboard" && args[2] == "--json" || args[1] == "--json" && args[2] == "--dashboard") ||
		len(args) >= 3 && args[0] == "import" && args[1] == "codex" && args[2] == "--manager"
}
