package relay

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"io"
	"net/http"
	"strings"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/manager/provider"
)

const proxyAddress = "127.0.0.1:43180"
const proxyTokenSize = 52

type proxyAdmission struct {
	digest [sha256.Size]byte
	client commandSession
	linked func() bool
}

func validProxyToken(token string) bool {
	return len(token) == proxyTokenSize && strings.IndexFunc(token, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= '2' && r <= '7')
	}) < 0
}

func newProxyAdmission(token string) *proxyAdmission {
	return &proxyAdmission{digest: sha256.Sum256([]byte(token)), client: commandSession{attached: context.Background()}}
}

type proxyProvider interface {
	ProxyRequest(context.Context, provider.RelayCredential, string, string, string, []byte, http.Header) (*http.Request, error)
}

func (s *worker) serveProxy(w http.ResponseWriter, r *http.Request) {
	// Absolute URLs and escaped paths are rejected. The only authority
	// accepted here is the loopback listener's actual address.
	token, path, found := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	digest := sha256.Sum256([]byte(token))
	if !found || r.Host != s.address || !strings.HasPrefix(r.RequestURI, "/") ||
		r.URL.EscapedPath() != r.URL.Path || subtle.ConstantTimeCompare(digest[:], s.proxy.digest[:]) != 1 {
		reject(w, 401, "Invalid linked proxy session.")
		return
	}
	path = "/" + path
	if !proxyEndpoint(r.Method, path, r.URL.RawQuery) {
		reject(w, 404, "Unknown Codex proxy endpoint.")
		return
	}
	provider, ok := s.provider.(proxyProvider)
	if !ok {
		reject(w, 503, "Codex proxy routing is unavailable.")
		return
	}
	if !s.beginProxy() {
		reject(w, 503, "The Codex proxy is stopping.")
		return
	}
	defer s.end()
	raw, ok := readRequest(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost && len(raw) != 0 {
		reject(w, 400, "Invalid body for a read-only Codex endpoint.")
		return
	}
	s.forward(w, r, &s.proxy.client, path == "/backend-api/codex/responses", func(ctx context.Context, grant manager.RelayGrant) (*http.Request, error) {
		return provider.ProxyRequest(ctx, grant.RelayCredential, r.Method, path, r.URL.RawQuery, raw, r.Header)
	})
}

func (s *worker) beginProxy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed() {
		return false
	}
	s.active++
	return true
}

func proxyEndpoint(method, path, query string) bool {
	switch path {
	case "/backend-api/codex/responses", "/backend-api/codex/responses/compact":
		return method == http.MethodPost && query == ""
	case "/backend-api/codex/models":
		return (method == http.MethodGet || method == http.MethodHead) && len(query) <= 512
	case "/backend-api/wham/usage":
		return (method == http.MethodGet || method == http.MethodHead) && query == ""
	default:
		return false
	}
}

func readRequest(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.ContentLength < 0 || len(r.TransferEncoding) != 0 || r.ContentLength > maxBody {
		reject(w, 413, "A fixed length request of at most 64 MiB is required.")
		return nil, false
	}
	if enc := r.Header.Get("Content-Encoding"); enc != "" && enc != "identity" {
		reject(w, 415, "Use uncompressed requests.")
		return nil, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil || int64(len(raw)) != r.ContentLength {
		reject(w, 400, "Invalid Codex request body.")
		return nil, false
	}
	return raw, true
}
