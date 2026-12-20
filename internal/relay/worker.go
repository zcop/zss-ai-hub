//go:build linux || darwin

package relay

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Generate a loopback leaf per process. Only the public certificate goes
// to attached clients. There is no CA installation or private key file.
func certificate() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: serial, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

func certPath(root string) string { return filepath.Join(root, "relay", "loopback.pem") }

func publishCert(root string, cert tls.Certificate) error {
	file, err := os.CreateTemp(filepath.Join(root, "relay"), "cert-*")
	if err != nil {
		return errControl
	}
	defer os.Remove(file.Name())
	err = pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	if file.Close() != nil || err != nil || os.Rename(file.Name(), certPath(root)) != nil {
		return errControl
	}
	return nil
}

func upstream() *http.Transport {
	return &http.Transport{
		DialContext:        (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:    &tls.Config{MinVersion: tls.VersionTLS12},
		DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout: 60 * time.Second, ResponseHeaderTimeout: 2 * time.Minute,
		MaxResponseHeaderBytes: 128 << 10,
	}
}

func serve(ctx context.Context, m Service, provider Provider, transport http.RoundTripper, ready io.Writer) error {
	return serveRelay(ctx, m, provider, transport, func() error {
		_, err := ready.Write([]byte{1})
		return err
	}, nil)
}

func serveRelay(ctx context.Context, m Service, provider Provider, transport http.RoundTripper, ready func() error, launch LaunchFunc) (result error) {
	return serveWorker(ctx, m, provider, transport, ready, launch, "")
}

func serveWorker(ctx context.Context, m Service, provider Provider, transport http.RoundTripper, ready func() error, launch LaunchFunc, proxyToken string) (result error) {
	root := m.Root()
	// A manager may hold a shared lease for the instant it reads status.
	// Retry that race rather than publishing a false startup success.
	var lock *os.File
	deadline := time.Now().Add(time.Second)
	for {
		f, err := lease(root, true)
		if err != nil {
			return err
		}
		if f != nil {
			lock = f
			break
		}
		if time.Now().After(deadline) {
			return errControl
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	unlock := sync.OnceValue(lock.Close)
	defer unlock()
	defer func() {
		restore, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		result = errors.Join(result, m.ResumeStandalone(restore, unlock))
	}()
	address := "127.0.0.1:0"
	var tlsConfig *tls.Config
	if proxyToken == "" {
		cert, err := certificate()
		if err != nil {
			return err
		}
		if err := publishCert(root, cert); err != nil {
			return err
		}
		defer os.Remove(certPath(root))
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	} else {
		address = proxyAddress
	}
	loopback, err := net.Listen("tcp4", address)
	if err != nil {
		return err
	}
	defer loopback.Close()
	control, err := openSocket(root)
	if err != nil {
		return err
	}
	defer control.Close()

	s := newWorker(m, provider, transport, loopback.Addr().String())
	s.temporary = launch != nil
	if proxyToken != "" {
		s.proxy = newProxyAdmission(proxyToken)
		source, ok := m.(interface{ DefaultHome() (string, error) })
		config, supported := provider.(interface{ LinkedLegacyProxy(string) (bool, error) })
		if ok && supported {
			home, err := source.DefaultHome()
			if err != nil {
				return err
			}
			s.proxy.linked = func() bool {
				linked, err := config.LinkedLegacyProxy(home)
				return linked || err != nil
			}
		}
	}
	// Resolve the stored selection after acquiring the lease and binding
	// listeners, before either the launcher or another client can attach.
	if err := m.ResumeRelay(ctx); err != nil {
		return err
	}
	server := &http.Server{
		Handler: s, TLSConfig: tlsConfig,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 64 << 10,
		ErrorLog: log.New(io.Discard, "", 0),
	}
	defer server.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var clientDone chan error
	if launch != nil {
		bearer, revoke, err := s.attach()
		if err != nil {
			return err
		}
		clientDone = make(chan error, 1)
		defer func() {
			cancel()
			if clientDone != nil {
				<-clientDone
			}
		}()
		go func(done chan<- error) {
			err := launch(ctx, s.address, certPath(root), bearer)
			revoke()
			done <- err
		}(clientDone)
	}
	done := make(chan error, 2)
	go func() {
		if tlsConfig != nil {
			done <- server.ServeTLS(loopback, "", "")
		} else {
			done <- server.Serve(loopback)
		}
	}()
	go func() { done <- s.serveControl(ctx, control) }()
	if err := ready(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
	case <-s.stopping:
	case result = <-clientDone:
		clientDone = nil
	case err := <-done:
		return err
	}
	control.Close()
	// A normal stop is admitted only while idle. Signals revoke attached
	// sessions and explicitly cancel ongoing upstream requests.
	if ctx.Err() != nil || s.temporary {
		server.Close()
	} else {
		drain, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		if err := server.Shutdown(drain); err != nil {
			return err
		}
	}
	// Join control handlers (including the writer acknowledging stop)
	// before releasing the service lease.
	<-done
	<-done
	return result
}
