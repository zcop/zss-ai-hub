package manager

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"zss.local/zai/internal/proxy"
)

var (
	errProxyLineAddress = errors.New("expected IPv4:port or [IPv6]:port")
	errProxyLineAuth    = errors.New("expected a username and password")
	errProxyLineScheme  = errors.New("choose http, https, socks5 or socks5h")

	proxySchemePrefix = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)
	proxyAddressFirst = regexp.MustCompile(`^(\[[0-9a-fA-F:.]+\]|[0-9]+(?:\.[0-9]+){3})(?::|[ \t]*[,;|][ \t]*|[ \t]+)([0-9]+)(.*)$`)
	proxySeparator    = regexp.MustCompile(`^(?:[ \t]*[:,;|][ \t]*|[ \t]+)`)
)

// ParseProxyLine accepts one proxy list entry without resolving any names.
// An explicit scheme overrides the fallback. Bare entries default to HTTP.
// The caller supplies the display name and pool before saving the endpoint.
func ParseProxyLine(line, defaultScheme string) (ProxyConfig, error) {
	if len(line) > 4096 || !utf8.ValidString(line) || strings.ContainsAny(line, "\r\n\x00") {
		return ProxyConfig{}, errInvalidProxyConfig
	}
	line = strings.TrimSpace(line)
	prefix := proxySchemePrefix.FindString(line)
	scheme := strings.ToLower(defaultScheme)
	if prefix != "" {
		scheme = strings.ToLower(strings.TrimSuffix(prefix, "://"))
		line = line[len(prefix):]
	} else if scheme == "" {
		scheme = "http"
	}
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return ProxyConfig{}, errProxyLineScheme
	}

	address, username, password, err := splitProxyLine(line, prefix != "")
	if err != nil {
		return ProxyConfig{}, err
	}
	addr, err := netip.ParseAddrPort(address)
	if err != nil || addr.Port() == 0 || addr.Addr().Zone() != "" {
		return ProxyConfig{}, errProxyLineAddress
	}
	endpoint := url.URL{Scheme: scheme, Host: addr.String()}
	cfg := ProxyConfig{
		URL: endpoint.String(), IP: addr.Addr().String(), Seats: 1,
		Username: username, Password: password, CredentialsSet: username != "",
	}
	if cfg.CredentialsSet {
		endpoint.User = url.UserPassword(username, password)
	}
	// Apply the transport's checks to the complete URL, keeping all userinfo
	// out of the public endpoint and returning only fixed diagnostic text.
	if err := proxy.Validate(proxy.Config{ID: "import", URL: endpoint.String(), IP: cfg.IP}); err != nil {
		return ProxyConfig{}, errInvalidProxyConfig
	}
	return cfg, nil
}

func splitProxyLine(line string, explicitScheme bool) (address, username, password string, err error) {
	var auth string
	var encoded bool
	if fields := proxyAddressFirst.FindStringSubmatch(line); fields != nil {
		address = fields[1] + ":" + fields[2]
		rest := fields[3]
		if rest == "" || rest == "/" {
			return address, "", "", nil
		}
		separator := proxySeparator.FindString(rest)
		if separator == "" {
			return "", "", "", errProxyLineAddress
		}
		auth = rest[len(separator):]
		// A second proxy URL on this line could otherwise send its login
		// to the first address as an ordinary username and password.
		if proxySchemePrefix.MatchString(auth) {
			return "", "", "", errProxyLineAddress
		}
		if at := strings.LastIndexByte(auth, '@'); at >= 0 {
			if _, err := netip.ParseAddrPort(strings.TrimSuffix(auth[at+1:], "/")); err == nil {
				return "", "", "", errProxyLineAddress
			}
		}
	} else {
		// Credentials before the address use user:password@ip:port or
		// user:password ip:port. Keep @ inside the password intact.
		i := strings.LastIndexAny(line, "@ \t")
		if i < 0 {
			return "", "", "", errProxyLineAddress
		}
		auth = strings.TrimSpace(line[:i])
		address = strings.TrimSuffix(line[i+1:], "/")
		encoded = explicitScheme && line[i] == '@'
	}
	if encoded {
		// Let net/url validate and decode URL userinfo once. Plain list
		// fields retain literal percent signs.
		u, parseErr := url.Parse("http://" + line)
		if parseErr != nil || u.User == nil || u.Host != address {
			return "", "", "", errProxyLineAuth
		}
		username = u.User.Username()
		password, _ = u.User.Password()
		if !utf8.ValidString(username) || !utf8.ValidString(password) {
			return "", "", "", errProxyLineAuth
		}
	} else {
		// Split only once so punctuation in the password survives verbatim.
		i := strings.IndexAny(auth, ": \t,;|")
		if i < 1 {
			return "", "", "", errProxyLineAuth
		}
		username = auth[:i]
		separator := proxySeparator.FindString(auth[i:])
		password = auth[i+len(separator):]
		if strings.ContainsAny(password, " \t") {
			return "", "", "", errProxyLineAuth
		}
	}
	// Never reinterpret a second numeric endpoint as login details.
	if _, parseErr := netip.ParseAddr(auth); parseErr == nil {
		return "", "", "", errProxyLineAddress
	}
	if username == "" || password == "" || strings.HasPrefix(username, "[") ||
		strings.Contains(username, ".") && strings.Trim(username, "0123456789.") == "" {
		return "", "", "", errProxyLineAuth
	}
	return address, username, password, nil
}
