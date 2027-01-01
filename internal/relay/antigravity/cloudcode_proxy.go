package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/antigravity/failure"
	"zss.local/zai/internal/relay/commands"
	"zss.local/zai/internal/relay/commands/syntax"
)

const (
	// DefaultCloudCodeURL is the upstream CloudCode endpoint used by native agy.
	DefaultCloudCodeURL = "https://daily-cloudcode-pa.googleapis.com"

	cloudCodeTokenRefreshMargin = 2 * time.Minute
	cloudCodeMaxErrorBytes      = 64 << 10
	cloudCodeLookupTimeout      = 15 * time.Second
)

// CloudCodeProxy is a loopback HTTP reverse proxy for native agy's CloudCode
// (v1internal) protocol. The native agy frontend keeps full ownership of tool
// execution, native UI rendering, permissions, PATH, and model discovery, while
// ZAI injects the active profile's OAuth token and companion project, handles
// //zai local commands, and transparently rotates profiles on quota exhaustion.
type CloudCodeProxy struct {
	Selector     Selector
	Upstream     string
	AllowedHost  string
	Client       *http.Client
	LoadToken    func(home string) (antigravity.AccessToken, error)
	RefreshToken func(ctx context.Context, home string) (antigravity.AccessToken, error)

	mu           sync.Mutex
	projects     map[string]cachedProject
	tokens       map[string]cachedToken
	refreshLocks map[string]*sync.Mutex
}

type cachedProject struct {
	id                string
	credentialVersion string
}

type cachedToken struct {
	token antigravity.AccessToken
	home  string
}

func NewCloudCodeProxy(selector Selector) *CloudCodeProxy {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 60 * time.Second
	transport.TLSHandshakeTimeout = 15 * time.Second
	return &CloudCodeProxy{
		Selector: selector,
		Upstream: DefaultCloudCodeURL,
		Client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		LoadToken:    antigravity.LoadAccessToken,
		RefreshToken: antigravity.RefreshAccessToken,
		projects:     make(map[string]cachedProject),
		tokens:       make(map[string]cachedToken),
		refreshLocks: make(map[string]*sync.Mutex),
	}
}

// ListenCloudCodeProxy opens a loopback TCP listener for native agy's CLOUD_CODE_URL.
func ListenCloudCodeProxy() (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:0")
}

// ServeCloudCodeProxy serves the CloudCode proxy until ctx is canceled or the
// listener fails. The listener is always closed on return.
func ServeCloudCodeProxy(ctx context.Context, listener net.Listener, proxy *CloudCodeProxy) error {
	if listener == nil {
		return errors.New("AGY proxy listener is nil")
	}
	if proxy == nil || proxy.Selector == nil {
		return errors.New("AGY proxy selector is unavailable")
	}
	if proxy.AllowedHost == "" {
		proxy.AllowedHost = listener.Addr().String()
	}
	server := &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer listener.Close()
	go func() {
		<-ctx.Done()
		shutdown, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_ = server.Shutdown(shutdown)
	}()
	err := server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return nil
	}
	return fmt.Errorf("AGY proxy stopped: %w", err)
}

func (p *CloudCodeProxy) upstreamBase() string {
	if p.Upstream != "" {
		return strings.TrimRight(p.Upstream, "/")
	}
	return DefaultCloudCodeURL
}

func (p *CloudCodeProxy) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

func (p *CloudCodeProxy) loadTokenFunc() func(string) (antigravity.AccessToken, error) {
	if p.LoadToken != nil {
		return p.LoadToken
	}
	return antigravity.LoadAccessToken
}

func (p *CloudCodeProxy) refreshTokenFunc() func(context.Context, string) (antigravity.AccessToken, error) {
	if p.RefreshToken != nil {
		return p.RefreshToken
	}
	return antigravity.RefreshAccessToken
}

func allowedCloudCodePath(path string) bool {
	return strings.HasPrefix(path, "/v1internal:") || strings.HasPrefix(path, "/v1internal/")
}

func (p *CloudCodeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.AllowedHost != "" && r.Host != p.AllowedHost {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !allowedCloudCodePath(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	if p.Selector == nil {
		http.Error(w, "Antigravity selector is unavailable", http.StatusServiceUnavailable)
		return
	}
	body, err := readCloudCodeBody(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	isStream := r.URL.Path == "/v1internal:streamGenerateContent"
	isGenerate := r.URL.Path == "/v1internal:generateContent"
	isGeneration := isStream || isGenerate
	isLoadCodeAssist := r.URL.Path == "/v1internal:loadCodeAssist"

	if isStream {
		if prompt, ok := extractCloudCodePrompt(body); ok {
			if line, local := syntax.Match(prompt); local {
				p.handleLocalCommand(r.Context(), w, line)
				return
			}
		}
	}

	var model, family string
	if isGeneration {
		model = extractJSONString(body, "model")
		family = antigravity.ModelFamily(model)
		// Strip any prior local //zai commands and [zai local] replies from
		// conversation history so they never leave the machine.
		body = stripLocalTurns(body)
	}

	target, err := p.resolveTarget(r.Context(), family, isGeneration)
	if err != nil {
		writeCloudCodeError(w, err)
		return
	}

	switchedOnce := false
	for attempt := 0; attempt < 2; attempt++ {
		resp, usedToken, err := p.doUpstreamWithTokenRefresh(r, target, body, isLoadCodeAssist)
		if err != nil {
			if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
				return
			}
			http.Error(w, "upstream request failed", http.StatusBadGateway)
			return
		}

		// Auth failure after token refresh attempt: report to manager on generation calls.
		if resp.StatusCode == http.StatusUnauthorized && isGeneration && target.ID != "" {
			if target.Activation != 0 {
				_ = p.Selector.ReportWorkerOutcome(r.Context(), target, "auth_check", resp.StatusCode)
			}
			copyCloudCodeResponse(w, resp, isStream)
			return
		}

		// Handle 429 quota rejection with transparent failover before streaming.
		if resp.StatusCode == http.StatusTooManyRequests && isGeneration && !switchedOnce && target.ID != "" {
			errBody, _ := readBoundedAndClose(resp.Body, cloudCodeMaxErrorBytes)
			if isQuotaRejection(resp.StatusCode, errBody) {
				switchedOnce = true
				_ = p.Selector.ReportWorkerQuota(r.Context(), target)
				nextTarget, nextErr := p.resolveTarget(r.Context(), family, true)
				if nextErr == nil && nextTarget.ID != "" && nextTarget.ID != target.ID {
					target = nextTarget
					continue
				}
			}
			copyBufferedResponse(w, resp, errBody)
			return
		}

		// Report account verification requirement on 403 generation calls.
		if resp.StatusCode == http.StatusForbidden && isGeneration && target.ID != "" {
			errBody, _ := readBoundedAndClose(resp.Body, cloudCodeMaxErrorBytes)
			if info := classifyCloudCodeError(resp.StatusCode, errBody); info.Health == "verification_required" {
				_ = p.Selector.ReportWorkerOutcome(r.Context(), target, "verification_required", resp.StatusCode)
			}
			copyBufferedResponse(w, resp, errBody)
			return
		}

		// Cache cloudaicompanionProject from loadCodeAssist responses.
		if isLoadCodeAssist && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, GeminiMaxRequestBytes))
			_ = resp.Body.Close()
			if readErr != nil {
				http.Error(w, "failed reading upstream response", http.StatusBadGateway)
				return
			}
			if target.ID != "" {
				if proj := extractJSONString(respBody, "cloudaicompanionProject"); proj != "" {
					p.setProject(target.ID, target.CredentialVersion, proj)
				}
			}
			// Keep token cache consistent if upstream accepted it.
			_ = usedToken
			copyBufferedResponse(w, resp, respBody)
			return
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 && isGeneration && target.TrackRecovery {
			_ = p.Selector.ReportWorkerOutcome(r.Context(), target, "ok", 0)
		}
		copyCloudCodeResponse(w, resp, isStream)
		return
	}
}

func (p *CloudCodeProxy) handleLocalCommand(ctx context.Context, w http.ResponseWriter, line string) {
	local := commands.Handler{
		Catalog:  p.Selector,
		Provider: "antigravity",
		AuthMode: "google_oauth",
		Label:    "Antigravity",
		Switch:   p.Selector.SwitchReady,
		Acknowledge: func(context.Context) string {
			return "Turn acknowledgement is not needed in native proxy mode."
		},
	}
	reply := syntax.ReplyMarker + " " + local.Run(ctx, line)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	payload := map[string]any{
		"response": map[string]any{
			"candidates": []any{
				map[string]any{
					"index": 0,
					"content": map[string]any{
						"role":  "model",
						"parts": []any{map[string]any{"text": reply}},
					},
					"finishReason": "STOP",
				},
			},
		},
	}
	if data, err := json.Marshal(payload); err == nil {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
}

func (p *CloudCodeProxy) resolveTarget(ctx context.Context, family string, prepare bool) (manager.WorkerTarget, error) {
	if prepare {
		if _, err := waitForProfile(ctx, func(ctx context.Context) (string, error) {
			return p.Selector.PrepareWorkerTurn(ctx, family)
		}); err != nil {
			return manager.WorkerTarget{}, err
		}
	}
	target, err := waitForProfile(ctx, func(ctx context.Context) (manager.WorkerTarget, error) {
		return p.Selector.WorkerTargetForFamily(ctx, family)
	})
	if err != nil {
		// Allow non-generation calls (e.g. model list, loadCodeAssist) to keep
		// working when the active profile only has a family hold so the user
		// can still switch models or run //zai switch.
		if !prepare && errors.Is(err, manager.ErrWorkerFamilyHeld) {
			home, homeErr := p.Selector.WorkerHistoryHome(ctx)
			if homeErr == nil && home != "" {
				return manager.WorkerTarget{Home: home}, nil
			}
		}
		return manager.WorkerTarget{}, err
	}
	return target, nil
}

func (p *CloudCodeProxy) doUpstreamWithTokenRefresh(r *http.Request, target manager.WorkerTarget, body []byte, isLoadCodeAssist bool) (*http.Response, string, error) {
	tok, err := p.tokenFor(r.Context(), target, false)
	if err != nil {
		return nil, "", err
	}
	reqBody := body
	if !isLoadCodeAssist && len(body) > 0 && hasJSONKey(body, "project") {
		proj, projErr := p.projectFor(r.Context(), target, tok.Token, r.Header)
		if projErr != nil || proj == "" {
			if projErr == nil {
				projErr = errors.New("could not verify companion project for profile")
			}
			return nil, "", projErr
		}
		reqBody = replaceJSONProject(body, proj)
	}
	resp, err := p.sendUpstream(r, reqBody, tok.Token)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, tok.Token, nil
	}
	// Retry once after forcing a token refresh.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, cloudCodeMaxErrorBytes))
	_ = resp.Body.Close()

	refreshed, refreshErr := p.tokenFor(r.Context(), target, true)
	if refreshErr != nil || refreshed.Token == "" {
		return &http.Response{
			StatusCode: http.StatusUnauthorized,
			Status:     "401 Unauthorized",
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"authentication required"}}`)),
		}, "", nil
	}
	if !isLoadCodeAssist && len(body) > 0 && hasJSONKey(body, "project") {
		proj, projErr := p.projectFor(r.Context(), target, refreshed.Token, r.Header)
		if projErr != nil || proj == "" {
			if projErr == nil {
				projErr = errors.New("could not verify companion project for profile")
			}
			return nil, "", projErr
		}
		reqBody = replaceJSONProject(body, proj)
	}
	resp, err = p.sendUpstream(r, reqBody, refreshed.Token)
	return resp, refreshed.Token, err
}

func (p *CloudCodeProxy) tokenFor(ctx context.Context, target manager.WorkerTarget, forceRefresh bool) (antigravity.AccessToken, error) {
	if target.Home == "" {
		return antigravity.AccessToken{}, errors.New("profile home is unavailable")
	}
	key := target.ID
	if key == "" {
		key = target.Home
	}
	if !forceRefresh {
		p.mu.Lock()
		cached, ok := p.tokens[key]
		p.mu.Unlock()
		if ok && cached.home == target.Home && !cached.token.Expiring(time.Now().UTC(), cloudCodeTokenRefreshMargin) {
			return cached.token, nil
		}
		tok, err := p.loadTokenFunc()(target.Home)
		if err == nil && !tok.Expiring(time.Now().UTC(), cloudCodeTokenRefreshMargin) {
			p.mu.Lock()
			p.tokens[key] = cachedToken{token: tok, home: target.Home}
			p.mu.Unlock()
			return tok, nil
		}
	}
	lock := p.refreshLock(key)
	lock.Lock()
	defer lock.Unlock()
	if !forceRefresh {
		if tok, err := p.loadTokenFunc()(target.Home); err == nil && !tok.Expiring(time.Now().UTC(), cloudCodeTokenRefreshMargin) {
			p.mu.Lock()
			p.tokens[key] = cachedToken{token: tok, home: target.Home}
			p.mu.Unlock()
			return tok, nil
		}
	}
	tok, err := p.refreshTokenFunc()(ctx, target.Home)
	if err != nil {
		// Fall back to whatever token is currently on disk if not forced.
		if !forceRefresh {
			if diskTok, diskErr := p.loadTokenFunc()(target.Home); diskErr == nil && diskTok.Token != "" {
				return diskTok, nil
			}
		}
		return antigravity.AccessToken{}, err
	}
	p.mu.Lock()
	p.tokens[key] = cachedToken{token: tok, home: target.Home}
	p.mu.Unlock()
	return tok, nil
}

func (p *CloudCodeProxy) refreshLock(key string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	lock := p.refreshLocks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		p.refreshLocks[key] = lock
	}
	return lock
}

func (p *CloudCodeProxy) setProject(profileID, credentialVersion, project string) {
	if profileID == "" || project == "" {
		return
	}
	p.mu.Lock()
	p.projects[profileID] = cachedProject{id: project, credentialVersion: credentialVersion}
	p.mu.Unlock()
}

func (p *CloudCodeProxy) projectFor(ctx context.Context, target manager.WorkerTarget, token string, hdrs http.Header) (string, error) {
	if target.ID == "" {
		return "", nil
	}
	p.mu.Lock()
	cached := p.projects[target.ID]
	p.mu.Unlock()
	if cached.id != "" && cached.credentialVersion == target.CredentialVersion {
		return cached.id, nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, cloudCodeLookupTimeout)
	defer cancel()
	payload := []byte(`{"metadata":{"ideType":"ANTIGRAVITY"}}`)
	req, err := http.NewRequestWithContext(lookupCtx, http.MethodPost, p.upstreamBase()+"/v1internal:loadCodeAssist", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	copyForwardHeaders(req.Header, hdrs)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("loadCodeAssist HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	proj := extractJSONString(raw, "cloudaicompanionProject")
	if proj != "" {
		p.setProject(target.ID, target.CredentialVersion, proj)
	}
	return proj, nil
}

func copyForwardHeaders(dst, src http.Header) {
	skip := hopByHopHeaders(src)
	for name, values := range src {
		lower := strings.ToLower(name)
		if skip[lower] {
			continue
		}
		switch lower {
		// Never leak the frontend's own credentials, host, framing, or encoding
		// (Go's Transport sets Accept-Encoding: gzip and decompresses automatically).
		case "authorization", "cookie", "host", "content-length", "accept-encoding":
			continue
		}
		for _, v := range values {
			dst.Add(name, v)
		}
	}
}

func (p *CloudCodeProxy) sendUpstream(r *http.Request, body []byte, token string) (*http.Response, error) {
	targetURL := p.upstreamBase() + r.URL.RequestURI()
	var reader io.Reader
	if r.Method == http.MethodPost && len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, reader)
	if err != nil {
		return nil, err
	}
	if r.Method == http.MethodPost {
		req.ContentLength = int64(len(body))
	}
	copyForwardHeaders(req.Header, r.Header)
	req.Header.Set("Authorization", "Bearer "+token)
	return p.client().Do(req)
}

func readCloudCodeBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r.Method != http.MethodPost {
		return nil, nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, GeminiMaxRequestBytes+1))
	if err != nil {
		return nil, errors.New("invalid AGY request body")
	}
	if len(raw) > GeminiMaxRequestBytes {
		return nil, errors.New("AGY request body too large")
	}
	return raw, nil
}

func readBoundedAndClose(body io.ReadCloser, limit int64) ([]byte, error) {
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, limit))
}

func copyBufferedResponse(w http.ResponseWriter, resp *http.Response, body []byte) {
	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func copyCloudCodeResponse(w http.ResponseWriter, resp *http.Response, stream bool) {
	defer resp.Body.Close()
	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	if !stream {
		_, _ = io.Copy(w, resp.Body)
		return
	}
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func hopByHopHeaders(h http.Header) map[string]bool {
	skip := map[string]bool{
		"connection":          true,
		"keep-alive":          true,
		"proxy-authenticate":  true,
		"proxy-authorization": true,
		"te":                  true,
		"trailer":             true,
		"transfer-encoding":   true,
		"upgrade":             true,
	}
	for _, conn := range h.Values("Connection") {
		for _, tok := range strings.Split(conn, ",") {
			if name := strings.ToLower(strings.TrimSpace(tok)); name != "" {
				skip[name] = true
			}
		}
	}
	return skip
}

func copyResponseHeaders(dst, src http.Header) {
	skip := hopByHopHeaders(src)
	for name, values := range src {
		lower := strings.ToLower(name)
		if skip[lower] || lower == "content-length" || lower == "content-encoding" {
			continue
		}
		for _, v := range values {
			dst.Add(name, v)
		}
	}
}

func writeCloudCodeError(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable
	message := gatewayWorkerError(err)
	if errors.Is(err, manager.ErrWorkerLoginRequired) {
		status = http.StatusUnauthorized
	} else if errors.Is(err, manager.ErrWorkerVerificationRequired) {
		status = http.StatusForbidden
	} else if errors.Is(err, manager.ErrWorkerFamilyHeld) {
		status = http.StatusTooManyRequests
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": message,
		},
	})
}

func extractJSONString(data []byte, key string) string {
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return ""
	}
	raw, ok := doc[key]
	if !ok {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

func hasJSONKey(data []byte, key string) bool {
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return false
	}
	_, ok := doc[key]
	return ok
}

// replaceJSONProject splices only the top-level "project" string value in
// place so key order, whitespace, large integers, and unescaped characters
// like <, >, and & remain byte-for-byte identical to the native agy request.
func replaceJSONProject(data []byte, project string) []byte {
	start, end, current, found := findTopLevelStringField(data, "project")
	if !found || current == project {
		return data
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(project); err != nil {
		return data
	}
	quoted := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	out := make([]byte, 0, len(data)-(end-start)+len(quoted))
	out = append(out, data[:start]...)
	out = append(out, quoted...)
	out = append(out, data[end:]...)
	return out
}

// findTopLevelStringField returns the byte range [start, end) of the JSON
// string literal value for a top-level object key, along with its decoded text.
func findTopLevelStringField(data []byte, target string) (start, end int, value string, found bool) {
	i, n := skipJSONWS(data, 0), len(data)
	if i >= n || data[i] != '{' {
		return 0, 0, "", false
	}
	i = skipJSONWS(data, i+1)
	if i >= n || data[i] == '}' {
		return 0, 0, "", false
	}
	for i < n {
		keyStart := i
		keyEnd, ok := scanJSONString(data, keyStart)
		if !ok {
			return 0, 0, "", false
		}
		var key string
		if json.Unmarshal(data[keyStart:keyEnd], &key) != nil {
			return 0, 0, "", false
		}
		i = skipJSONWS(data, keyEnd)
		if i >= n || data[i] != ':' {
			return 0, 0, "", false
		}
		valStart := skipJSONWS(data, i+1)
		if valStart >= n {
			return 0, 0, "", false
		}
		if key == target && data[valStart] == '"' {
			valEnd, ok := scanJSONString(data, valStart)
			if !ok {
				return 0, 0, "", false
			}
			var decoded string
			if json.Unmarshal(data[valStart:valEnd], &decoded) != nil {
				return 0, 0, "", false
			}
			return valStart, valEnd, decoded, true
		}
		valEnd, ok := skipJSONValue(data, valStart)
		if !ok {
			return 0, 0, "", false
		}
		i = skipJSONWS(data, valEnd)
		if i >= n {
			return 0, 0, "", false
		}
		if data[i] == ',' {
			i = skipJSONWS(data, i+1)
			continue
		}
		return 0, 0, "", false
	}
	return 0, 0, "", false
}

func skipJSONWS(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func scanJSONString(data []byte, start int) (int, bool) {
	if start >= len(data) || data[start] != '"' {
		return 0, false
	}
	i := start + 1
	for i < len(data) {
		switch data[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1, true
		default:
			i++
		}
	}
	return 0, false
}

func skipJSONValue(data []byte, start int) (int, bool) {
	i, n := skipJSONWS(data, start), len(data)
	if i >= n {
		return 0, false
	}
	switch data[i] {
	case '"':
		return scanJSONString(data, i)
	case '{', '[':
		depth := 1
		i++
		for i < n && depth > 0 {
			switch data[i] {
			case '"':
				end, ok := scanJSONString(data, i)
				if !ok {
					return 0, false
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
			i++
		}
		return i, depth == 0
	default:
		for i < n {
			switch data[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				return i, i > start
			}
			i++
		}
		return i, i > start
	}
}

// stripLocalTurns removes prior local //zai command user turns and their
// [zai local] model replies from request.contents. When no local turns are
// present, it returns data untouched so normal requests stay byte-for-byte 1:1.
func stripLocalTurns(data []byte) []byte {
	if !bytes.Contains(data, []byte(syntax.Prefix)) && !bytes.Contains(data, []byte(syntax.ReplyMarker)) {
		return data
	}
	var env struct {
		Request struct {
			Contents []json.RawMessage `json:"contents"`
		} `json:"request"`
	}
	if json.Unmarshal(data, &env) != nil || len(env.Request.Contents) == 0 {
		return data
	}
	kept := make([]json.RawMessage, 0, len(env.Request.Contents))
	removed := false
	for _, raw := range env.Request.Contents {
		if isLocalContentTurn(raw) {
			removed = true
			continue
		}
		kept = append(kept, raw)
	}
	if !removed {
		return data
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return data
	}
	reqObj, ok := doc["request"].(map[string]any)
	if !ok {
		return data
	}
	reqObj["contents"] = kept
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return data
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func isLocalContentTurn(raw json.RawMessage) bool {
	var item struct {
		Role  string `json:"role"`
		Parts []struct {
			Text *string `json:"text"`
		} `json:"parts"`
	}
	if json.Unmarshal(raw, &item) != nil || len(item.Parts) != 1 || item.Parts[0].Text == nil {
		return false
	}
	text := *item.Parts[0].Text
	switch item.Role {
	case "user":
		if prompt, valid := unwrapUserRequest(text); valid {
			_, local := syntax.Match(prompt)
			return local
		}
		_, local := syntax.Match(text)
		return local
	case "model":
		return strings.HasPrefix(strings.TrimSpace(text), syntax.ReplyMarker)
	default:
		return false
	}
}

// extractCloudCodePrompt returns the current user prompt text from a v1internal
// streamGenerateContent envelope when the last meaningful turn is a fresh text
// user request (never a functionResponse/tool loop continuation).
func extractCloudCodePrompt(body []byte) (string, bool) {
	var env struct {
		Request struct {
			Contents []map[string]any `json:"contents"`
		} `json:"request"`
	}
	if json.Unmarshal(body, &env) != nil || len(env.Request.Contents) == 0 {
		return "", false
	}
	contents := make([]any, len(env.Request.Contents))
	for i, c := range env.Request.Contents {
		contents[i] = c
	}
	end := len(contents)
	for end > 0 && geminiSystemNotice(contents[end-1]) {
		end--
	}
	if end == 0 {
		return "", false
	}
	last, ok := contents[end-1].(map[string]any)
	if !ok || last["role"] != "user" {
		return "", false
	}
	parts, ok := last["parts"].([]any)
	if !ok || len(parts) != 1 {
		return "", false
	}
	part, ok := parts[0].(map[string]any)
	if !ok {
		return "", false
	}
	if _, isFuncResp := part["functionResponse"]; isFuncResp {
		return "", false
	}
	text, ok := part["text"].(string)
	if !ok {
		return "", false
	}
	if prompt, valid := unwrapUserRequest(text); valid {
		return prompt, true
	}
	return "", false
}

func classifyCloudCodeError(status int, body []byte) failure.Info {
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &payload) == nil {
		for _, d := range payload.Error.Details {
			switch d.Reason {
			case "MODEL_CAPACITY_EXHAUSTED":
				return failure.Info{Health: "capacity", HTTPStatus: status}
			case "VALIDATION_REQUIRED":
				return failure.Info{Health: "verification_required", HTTPStatus: status}
			}
		}
		if payload.Error.Message != "" {
			if info := failure.Parse(fmt.Sprintf("%d %s", status, payload.Error.Message)); info.Health != "" {
				return info
			}
		}
		if payload.Error.Status != "" {
			if info := failure.Parse(fmt.Sprintf("%d %s", status, payload.Error.Status)); info.Health != "" {
				return info
			}
		}
	}
	return failure.Parse(fmt.Sprintf("%d", status))
}

func isQuotaRejection(status int, body []byte) bool {
	if status != http.StatusTooManyRequests {
		return false
	}
	return classifyCloudCodeError(status, body).Health != "capacity"
}
