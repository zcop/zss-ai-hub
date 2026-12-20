package proxy

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"time"
)

// The proxy URL determines the first TLS server name and credentials for
// CONNECT or SOCKS. DialContext remains pinned to a numeric first hop.
// net/http handles the subsequent verified TLS session to the upstream.
func newTransport(ep endpoint, rootTLS *tls.Config) *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if rootTLS != nil {
		tlsConfig.RootCAs = rootTLS.RootCAs
	}
	t := &http.Transport{
		DialContext:            dialer.DialContext,
		TLSClientConfig:        tlsConfig,
		DisableCompression:     true,
		MaxIdleConns:           8,
		MaxIdleConnsPerHost:    8,
		IdleConnTimeout:        60 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  2 * time.Minute,
		MaxResponseHeaderBytes: 128 << 10,
	}
	if ep.url != nil {
		t.Proxy = http.ProxyURL(ep.url)
		t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != ep.url.Host {
				return nil, ErrProxyUnavailable
			}
			conn, err := dialer.DialContext(ctx, "tcp", ep.address)
			if err != nil {
				return nil, err
			}
			// Bound a stalled proxy handshake even if the transport
			// finishes dialing after the initiating request cancels.
			if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
				conn.Close()
				return nil, err
			}
			return conn, nil
		}
	}
	return t
}
