package proxy

import (
	"context"
	"net"
	"time"
)

// Probe checks only whether the configured proxy first hop accepts a TCP
// connection. It never sends a provider request or resolves the proxy host.
func Probe(ctx context.Context, config Config) error {
	ep, err := parseEndpoint(config)
	if err != nil {
		return err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", ep.address)
	if err != nil {
		return ErrProxyUnavailable
	}
	return conn.Close()
}
