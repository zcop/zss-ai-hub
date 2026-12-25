package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
)

// Preserve the distinction between a dropped connection and a rejected
// proxy handshake without exposing the endpoint or the underlying error.
var ErrProxyNetwork = fmt.Errorf("transport interrupted: %w", ErrProxyUnavailable)

// ConnectionLost excludes explicit HTTP rejections and certificate errors.
// It describes connectivity only, never whether a request is safe to replay.
func ConnectionLost(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	// The standard transport wraps both protocol rejections and broken
	// sockets in these proxy operations. Inspect the cause before retrying.
	var op *net.OpError
	if errors.As(err, &op) {
		switch op.Op {
		case "proxyconnect", "socks connect":
			return ConnectionLost(op.Err)
		case "dial", "read", "write":
			return true
		}
	}
	var network net.Error
	var dns *net.DNSError
	return errors.Is(err, ErrProxyNetwork) || errors.Is(err, ErrUpstreamUnavailable) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
		errors.As(err, &dns) || errors.As(err, &network) && network.Timeout()
}
