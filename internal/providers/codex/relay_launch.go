package codex

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"zss.local/zai/internal/manager/provider"
)

var (
	relayModel      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
	relaySession    = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)
	errRelayOptions = errors.New("relay launch accepts only [--model MODEL] [resume|fork [SESSION_ID|--last]]")
)

// Parse a narrow set of launch options. Never allow a profile, --config,
// provider or remote override to redirect a window's local bearer.
func (Adapter) CheckRelayArgs(args []string) error {
	if len(args) >= 2 && (args[0] == "--model" || args[0] == "-m") && relayModel.MatchString(args[1]) {
		args = args[2:]
	}
	if len(args) == 0 {
		return nil
	}
	if (args[0] != "resume" && args[0] != "fork") || len(args) > 2 ||
		len(args) == 2 && args[1] != "--last" && !relaySession.MatchString(args[1]) {
		return errRelayOptions
	}
	return nil
}

func (a Adapter) LaunchRelay(ctx context.Context, home, address, certFile, token string, args []string, t provider.Terminal) error {
	if err := a.CheckRelayArgs(args); err != nil {
		return err
	}
	return a.launchRelay(ctx, home, address, certFile, token, args, t)
}

func relayProviderArgs(address string) []string {
	provider := fmt.Sprintf(`model_providers.zai={name="Z AI Hub",base_url="https://%s/v1",wire_api="responses",env_key="ZAI_RELAY_TOKEN",requires_openai_auth=false,supports_websockets=false,request_max_retries=0,stream_max_retries=0}`, address)
	return []string{"-c", `model_provider="zai"`, "-c", provider}
}

// Both the explicit relay launcher and the Bash wrapper validate their own
// option sets before this point. The provider and its address are fixed here.
func (a Adapter) launchRelay(ctx context.Context, home, address, certFile, token string, args []string, t provider.Terminal) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" || strings.Trim(port, "0123456789") != "" || port == "" || len(token) < 32 {
		return errRelayRoute
	}
	if !filepath.IsAbs(home) {
		return errRelayRoute
	}
	if _, err := a.OpenCredentialStore(home); err != nil {
		return err
	}
	// A private provider at CLI scope leaves normal settings and session
	// history in place. No manager profile credentials enter this command.
	options := append([]string{"--no-daemon"}, relayProviderArgs(address)...)
	cmd, err := command(ctx, append(options, args...)...)
	if err != nil {
		return err
	}
	for _, entry := range profileEnvironment(home) {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "OPENAI_BASE_URL", "OPENAI_API_BASE", "CHATGPT_BASE_URL", "CODEX_REMOTE",
			"CODEX_REMOTE_AUTH_TOKEN_ENV", "CODEX_PROFILE", "CODEX_MODEL_PROVIDER",
			"ZAI_RELAY_TOKEN", "CODEX_CA_CERTIFICATE", "NO_PROXY":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	noProxy := strings.Join([]string{os.Getenv("NO_PROXY"), os.Getenv("no_proxy"), "127.0.0.1", "localhost"}, ",")
	cmd.Env = append(cmd.Env, "ZAI_RELAY_TOKEN="+token, "CODEX_CA_CERTIFICATE="+certFile, "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = t.In, t.Out, t.Err
	err = cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return errors.New("could not launch Codex using the relay")
	}
	return err
}
