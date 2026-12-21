package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
)

const outboundProxyHelp = `Configure outbound proxies for Codex profiles

Usage:
  zai proxy [list] [--json]
  zai proxy overview [--json]
  zai proxy check NAME [--json]
  zai proxy check-all [--json]
  zai proxy status PROFILE [--json]
  zai proxy default [direct|auto-fill|dynamic] [--json]
  zai proxy set NAME --url URL --ip IP [--pool manual|auto-fill|dynamic] [--seats N] [--concurrent N|unlimited] [--credentials-stdin] [--json]
  zai proxy assign PROFILE NAME|--auto-fill|--dynamic|--direct [--json]
  zai proxy enable|disable|remove NAME [--json]

URL uses http://, https://, socks5://, or socks5h://. Supply the proxy
endpoint's literal IP. SOCKS5 resolves the provider hostname at the proxy.
To update credentials, redirect a JSON object with username and password to
--credentials-stdin. Set both values to empty strings to clear credentials.
New endpoints default to the manual pool, one seat and unlimited concurrent requests.
Set --concurrent to 1 through 1024 to limit requests per ZAI process, or use
--concurrent unlimited (0 in JSON) to remove the limit. Updates keep omitted
pool, seat and concurrency settings.
Use @ID in place of a profile name. --direct explicitly selects direct routing.
`

func outboundProxyCommand(ctx context.Context, args []string, terminal manager.Terminal) error {
	args, asJSON := splitJSON(args)
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, err := io.WriteString(terminal.Out, outboundProxyHelp)
		return err
	}
	action := "list"
	if len(args) > 0 {
		action, args = args[0], args[1:]
	}
	var config manager.ProxyConfig
	var mode, name string
	var err error
	switch action {
	case "list", "overview":
		if len(args) != 0 {
			return errors.New("usage: zai proxy [list|overview] [--json]")
		}
	case "default":
		if len(args) > 1 {
			return errors.New("usage: zai proxy default [direct|auto-fill|dynamic]")
		}
		if len(args) == 1 {
			mode = args[0]
		}
	case "check-all":
		if len(args) != 0 {
			return errors.New("usage: zai proxy check-all [--json]")
		}
	case "check", "status", "enable", "disable", "remove":
		if len(args) != 1 {
			return errors.New("specify a profile for status or a proxy for enable, disable, or remove")
		}
	case "set":
		config, err = parseOutboundProxyConfig(args, terminal.In)
		if err != nil {
			return err
		}
	case "assign":
		if len(args) != 2 {
			return errors.New("usage: zai proxy assign PROFILE NAME|--auto-fill|--dynamic|--direct")
		}
		switch args[1] {
		case "--auto-fill", "--dynamic", "--direct":
			mode = args[1][2:]
		default:
			mode, name = "manual", args[1]
		}
	default:
		return errors.New("unknown outbound proxy action, see zai proxy --help")
	}

	root, err := managerRoot()
	if err != nil {
		return err
	}
	var m *manager.Manager
	if action == "list" || action == "status" || action == "default" && mode == "" {
		m, err = manager.PreviewCatalog(root, codex.Adapter{})
	} else {
		m, err = manager.New(root, codex.Adapter{})
	}
	if err != nil {
		return err
	}
	defer m.Close()

	switch action {
	case "overview":
		overview, overviewErr := m.ProxyOverview(ctx)
		if overviewErr != nil {
			return overviewErr
		}
		policy, policyErr := m.Policy()
		if policyErr != nil {
			return policyErr
		}
		return json.NewEncoder(terminal.Out).Encode(struct {
			Endpoints []manager.ProxyEndpoint `json:"endpoints"`
			Profiles  []manager.ProxyProfile  `json:"profiles"`
			Default   string                  `json:"default"`
			Policy    manager.SwitchPolicy    `json:"policy"`
		}{overview.Endpoints, overview.Profiles, overview.Default, policy})
	case "check":
		endpoint, checkErr := m.CheckProxy(ctx, args[0])
		if asJSON {
			return errors.Join(checkErr, json.NewEncoder(terminal.Out).Encode(endpoint))
		}
		if endpoint.Name != "" {
			if err := printOutboundProxy(terminal.Out, endpoint); err != nil {
				return errors.Join(checkErr, err)
			}
		}
		return checkErr
	case "check-all":
		endpoints, checkErr := m.CheckProxies(ctx)
		if asJSON {
			return errors.Join(checkErr, json.NewEncoder(terminal.Out).Encode(struct {
				Proxies []manager.ProxyEndpoint `json:"proxies"`
			}{endpoints}))
		}
		for _, endpoint := range endpoints {
			if err := printOutboundProxy(terminal.Out, endpoint); err != nil {
				return err
			}
		}
		return checkErr
	case "default":
		mode, err := m.ProxyDefault(ctx, mode)
		if err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(terminal.Out).Encode(map[string]string{"mode": mode})
		}
		_, err = fmt.Fprintln(terminal.Out, mode)
		return err
	case "list":
		endpoints, err := m.ProxyEndpoints(ctx)
		if err != nil {
			return err
		}
		return writeOutboundProxyList(terminal.Out, asJSON, endpoints)
	case "set":
		endpoint, err := m.ConfigureProxy(ctx, config)
		if err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(terminal.Out).Encode(endpoint)
		}
		return printOutboundProxy(terminal.Out, endpoint)
	case "assign", "status":
		var assignment manager.ProxyAssignment
		if action == "assign" {
			assignment, err = m.AssignProxy(ctx, args[0], mode, name)
		} else {
			assignment, err = m.ProfileProxy(ctx, args[0])
		}
		if err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(terminal.Out).Encode(assignment)
		}
		state := "available"
		if assignment.Fallback && !assignment.Available {
			state = "direct-fallback"
		}
		if !assignment.Available {
			if !assignment.Fallback {
				state = "unavailable"
			}
		}
		if assignment.Proxy == "" {
			_, err = fmt.Fprintf(terminal.Out, "%s\t%s\t%s\n", assignment.Profile, assignment.Mode, state)
		} else {
			_, err = fmt.Fprintf(terminal.Out, "%s\t%s\t%s\t%s\n", assignment.Profile, assignment.Mode, assignment.Proxy, state)
		}
		return err
	case "enable", "disable":
		err = m.SetProxyEnabled(ctx, args[0], action == "enable")
	case "remove":
		err = m.RemoveProxy(ctx, args[0])
	}
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(terminal.Out).Encode(struct {
			Proxy  string `json:"proxy"`
			Action string `json:"action"`
		}{Proxy: args[0], Action: action})
	}
	_, err = fmt.Fprintf(terminal.Out, "%s\t%s\n", args[0], action)
	return err
}

func parseOutboundProxyConfig(args []string, in io.Reader) (manager.ProxyConfig, error) {
	var config manager.ProxyConfig
	errUsage := errors.New("usage: zai proxy set NAME --url URL --ip IP [--pool manual|auto-fill|dynamic] [--seats N] [--concurrent N|unlimited] [--credentials-stdin]")
	if len(args) < 2 {
		return config, errUsage
	}
	config.Name = args[0]
	flags := flag.NewFlagSet("proxy set", flag.ContinueOnError)
	// Flag errors can contain their actual values.
	flags.SetOutput(io.Discard)
	flags.StringVar(&config.URL, "url", "", "")
	flags.StringVar(&config.IP, "ip", "", "")
	flags.StringVar(&config.Pool, "pool", "", "")
	flags.IntVar(&config.Seats, "seats", 1, "")
	flags.Func("concurrent", "", func(value string) error {
		if strings.EqualFold(value, "unlimited") {
			config.MaxConcurrent = 0
			return nil
		}
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 0 {
			return errUsage
		}
		config.MaxConcurrent = limit
		return nil
	})
	flags.BoolVar(&config.CredentialsSet, "credentials-stdin", false, "")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || config.URL == "" || config.IP == "" {
		return manager.ProxyConfig{}, errUsage
	}
	config.KeepSeats, config.KeepMaxConcurrent = true, true
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "seats":
			config.KeepSeats = false
		case "concurrent":
			config.KeepMaxConcurrent = false
		}
	})
	endpoint, err := url.Parse(config.URL)
	if err != nil || endpoint.Hostname() == "" {
		return manager.ProxyConfig{}, errors.New("invalid outbound proxy URL")
	}
	if endpoint.User != nil {
		return manager.ProxyConfig{}, errors.New("pass proxy credentials with --credentials-stdin")
	}
	if config.CredentialsSet {
		config.Username, config.Password, err = readProxyCredential(in)
		if err != nil {
			return manager.ProxyConfig{}, err
		}
	}
	return config, nil
}

func readProxyCredential(in io.Reader) (string, string, error) {
	errInput := errors.New("expected redirected JSON with a proxy username and password on stdin")
	if in == nil {
		return "", "", errInput
	}
	if file, ok := in.(*os.File); ok {
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return "", "", errInput
		}
	}
	const maxCredentialInput = 4096
	input, err := io.ReadAll(io.LimitReader(in, maxCredentialInput+1))
	if err != nil || len(input) > maxCredentialInput {
		return "", "", errInput
	}
	var value struct {
		Username *string `json:"username"`
		Password *string `json:"password"`
	}
	if err := json.Unmarshal(input, &value); err != nil || value.Username == nil || value.Password == nil ||
		*value.Username == "" && *value.Password != "" {
		return "", "", errInput
	}
	return *value.Username, *value.Password, nil
}

func writeOutboundProxyList(out io.Writer, asJSON bool, endpoints []manager.ProxyEndpoint) error {
	if asJSON {
		if endpoints == nil {
			endpoints = []manager.ProxyEndpoint{}
		}
		return json.NewEncoder(out).Encode(struct {
			Proxies []manager.ProxyEndpoint `json:"proxies"`
		}{Proxies: endpoints})
	}
	if len(endpoints) == 0 {
		_, err := fmt.Fprintln(out, "No outbound proxies configured.")
		return err
	}
	for _, endpoint := range endpoints {
		if err := printOutboundProxy(out, endpoint); err != nil {
			return err
		}
	}
	return nil
}

func printOutboundProxy(out io.Writer, endpoint manager.ProxyEndpoint) error {
	state := endpoint.Status
	if state == "" {
		state = "unknown"
	}
	concurrent := "Unlimited"
	if endpoint.MaxConcurrent > 0 {
		concurrent = strconv.Itoa(endpoint.MaxConcurrent)
	}
	seats := ""
	if endpoint.Pool != "dynamic" {
		seats = fmt.Sprintf("%d/%d profiles\t", endpoint.Members, endpoint.Seats)
	}
	_, err := fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s%s concurrent requests\n",
		endpoint.Name, endpoint.URL, state, endpoint.Pool, seats, concurrent)
	return err
}
