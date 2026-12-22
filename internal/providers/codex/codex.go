package codex

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"

	"zss.local/zai/internal/manager/provider"
)

type Adapter struct {
	legacyProxyURL string
}

func (Adapter) ID() string { return "codex" }

func (Adapter) Login(ctx context.Context, home string, deviceAuth bool, terminal provider.Terminal) error {
	return (Adapter{}).login(ctx, home, deviceAuth, terminal, "")
}

// LoginWithProxy keeps the native Codex sign-in flow on the profile's
// assigned route. It is used by the manager for re-login of proxied profiles.
func (Adapter) LoginWithProxy(ctx context.Context, home string, deviceAuth bool, terminal provider.Terminal, proxyURL string) error {
	return (Adapter{}).login(ctx, home, deviceAuth, terminal, proxyURL)
}

func (Adapter) login(ctx context.Context, home string, deviceAuth bool, terminal provider.Terminal, proxyURL string) error {
	if err := configureFileStorage(home); err != nil {
		return err
	}
	args := []string{"--no-daemon", "login"}
	if deviceAuth {
		args = append(args, "--device-auth")
	} else if handled, err := browserLogin(ctx, home, terminal, proxyURL); handled {
		return err
	}
	return run(ctx, home, args, terminal, proxyURL)
}

func (Adapter) Launch(ctx context.Context, home string, args []string, terminal provider.Terminal) error {
	return run(ctx, home, args, terminal, "")
}

func command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath("codex")
	if err != nil {
		return nil, errors.New("could not find a usable codex executable on PATH")
	}
	return exec.CommandContext(ctx, path, args...), nil
}

func run(ctx context.Context, home string, args []string, terminal provider.Terminal, proxyURL string) error {
	cmd, err := command(ctx, args...)
	if err != nil {
		return err
	}
	cmd.Env = profileEnvironmentForRoute(home, proxyURL)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal.In, terminal.Out, terminal.Err
	return cmd.Run()
}

// profileEnvironmentForRoute removes ambient proxy settings before applying
// the manager-selected route. This prevents a re-login from silently using a
// different proxy or going direct when the profile is isolated.
func profileEnvironmentForRoute(home, proxyURL string) []string {
	if proxyURL == "" {
		return profileEnvironment(home)
	}
	env := profileEnvironment(home)
	kept := env[:0]
	for _, item := range env {
		name, _, _ := strings.Cut(item, "=")
		switch strings.ToUpper(name) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			continue
		}
		kept = append(kept, item)
	}
	return append(kept,
		"HTTP_PROXY="+proxyURL,
		"HTTPS_PROXY="+proxyURL,
		"ALL_PROXY="+proxyURL,
		"NO_PROXY=127.0.0.1,localhost,::1",
		"no_proxy=127.0.0.1,localhost,::1",
	)
}

// Interactive clients keep the user's shell environment except for ambient
// Codex credentials that could override the explicitly selected profile.
func profileEnvironment(home string) []string {
	env := os.Environ()
	kept := env[:0]
	for _, item := range env {
		name, _, _ := strings.Cut(item, "=")
		switch strings.ToUpper(name) {
		case "CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN":
			continue
		}
		kept = append(kept, item)
	}
	return append(kept, "CODEX_HOME="+home)
}
