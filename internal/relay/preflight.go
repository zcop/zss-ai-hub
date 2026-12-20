//go:build linux || darwin

package relay

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

// Check verifies the HTTPS handshake and local admission without a service
// lease or catalog. No attachment exists, so the worker cannot forward a
// request even if another process discovers the temporary listener.
func Check(ctx context.Context, checkProvider func(context.Context, string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cert, err := certificate()
	if err != nil {
		return errors.New("cannot create the test relay certificate")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return errors.New("cannot verify the test relay certificate")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return errors.New("cannot open the test relay listener")
	}
	defer listener.Close()
	address := listener.Addr().String()
	server := &http.Server{
		Handler: newWorker(nil, nil, nil, address),
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert},
		},
		ReadHeaderTimeout: time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	defer server.Close()
	go server.ServeTLS(listener, "", "")
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+address+"/v1/responses", strings.NewReader("{}"))
	if err != nil {
		return errors.New("cannot prepare the local relay check")
	}
	response, err := client.Do(req)
	if err != nil {
		return errors.New("local relay HTTPS verification failed")
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		return errors.New("the local relay did not reject an unauthenticated check")
	}
	return checkProvider(ctx, address)
}
