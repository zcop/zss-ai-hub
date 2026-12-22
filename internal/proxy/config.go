// Package proxy routes provider HTTPS requests through a profile's assigned
// outbound proxy. It has no knowledge of credentials used by the provider.
package proxy

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const (
	directConcurrent = 8
	maxConcurrent    = 1024
)

var (
	ErrInvalidConfig       = errors.New("invalid outbound proxy configuration")
	ErrInvalidRoute        = errors.New("invalid outbound route")
	ErrProxyUnavailable    = errors.New("could not establish a connection through the assigned proxy")
	ErrUpstreamUnavailable = errors.New("upstream transport failed")
	ErrProxyBusy           = errors.New("outbound request limit reached")
	ErrNativeProxyTLS      = errors.New("native HTTPS proxy sign-in requires the pinned IP in the proxy URL and certificate")
)

// Config describes an explicit proxy endpoint. IP is the numeric address
// ZAI dials. The URL hostname is retained for HTTPS proxy certificate checks.
// MaxConcurrent covers all requests using this endpoint revision. Zero
// allows unlimited simultaneous requests through the proxy.
type Config struct {
	ID            string
	Revision      int64
	URL           string `json:"-"`
	IP            string `json:"-"`
	MaxConcurrent int
}

func (Config) String() string   { return "[private outbound proxy configuration]" }
func (Config) GoString() string { return "[private outbound proxy configuration]" }

// Route scopes connection reuse to one profile and endpoint revision.
// A nil Proxy explicitly selects the system route.
type Route struct {
	ProfileID      string
	Proxy          *Config
	DirectFallback bool
}

type endpoint struct {
	url     *url.URL
	address string
}

func Validate(c Config) error {
	_, err := parseEndpoint(c)
	return err
}

// NativeURL is private input for a client with only a proxy URL setting.
// Preserve the numeric first hop and ask SOCKS to resolve target names.
// HTTPS clients cannot specify a separate certificate name in that URL.
func (c Config) NativeURL() (string, error) {
	ep, err := parseEndpoint(c)
	if err != nil {
		return "", err
	}
	switch ep.url.Scheme {
	case "https":
		if !net.ParseIP(ep.url.Hostname()).Equal(net.ParseIP(c.IP)) {
			return "", ErrNativeProxyTLS
		}
	case "socks5":
		ep.url.Scheme = "socks5h"
	}
	ep.url.Host = ep.address
	return ep.url.String(), nil
}

func parseEndpoint(c Config) (endpoint, error) {
	if len(c.URL) > 4096 || len(c.IP) > 64 {
		return endpoint{}, ErrInvalidConfig
	}
	ip, ipErr := netip.ParseAddr(c.IP)
	u, err := url.Parse(c.URL)
	if ipErr != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() ||
		c.ID == "" || c.Revision < 0 || c.MaxConcurrent < 0 || c.MaxConcurrent > maxConcurrent ||
		err != nil || u.Host == "" || u.Opaque != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery {
		return endpoint{}, ErrInvalidConfig
	}
	host, port := u.Hostname(), u.Port()
	if !validHost(host) || strings.HasSuffix(u.Host, ":") {
		return endpoint{}, ErrInvalidConfig
	}
	switch u.Scheme {
	case "http":
		if port == "" {
			port = "80"
		}
	case "https":
		if port == "" {
			port = "443"
		}
	case "socks5", "socks5h":
		// The standard library always sends SOCKS destination names to
		// the proxy for resolution, for both of these schemes.
		if port == "" {
			port = "1080"
		}
	default:
		return endpoint{}, ErrInvalidConfig
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return endpoint{}, ErrInvalidConfig
	}
	if u.User != nil {
		name := u.User.Username()
		password, _ := u.User.Password()
		if !validProxyAuth(name, password, u.Scheme) {
			return endpoint{}, ErrInvalidConfig
		}
	}
	port = strconv.FormatUint(number, 10)
	u.Host, u.Path = net.JoinHostPort(host, port), ""
	return endpoint{url: u, address: net.JoinHostPort(ip.String(), port)}, nil
}

func validHost(host string) bool {
	if address, err := netip.ParseAddr(host); err == nil {
		return address.Zone() == ""
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
				char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}

func validProxyAuth(name, password, scheme string) bool {
	if name == "" || len(name) > 255 || len(password) > 255 ||
		strings.IndexFunc(name+password, func(c rune) bool { return c < ' ' || c == '\x7f' }) >= 0 {
		return false
	}
	return scheme == "socks5" || scheme == "socks5h" || !strings.Contains(name, ":")
}
