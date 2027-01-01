package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
)

type fakeProxySelector struct {
	mu          sync.Mutex
	active      manager.WorkerTarget
	next        *manager.WorkerTarget
	quotaCalls  int
	outcomes    []string
	switchCalls int
}

func (f *fakeProxySelector) Root() string { return "" }
func (f *fakeProxySelector) SwitchReady(_ context.Context, _ string) (manager.Profile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchCalls++
	if f.next != nil {
		f.active = *f.next
		f.next = nil
	}
	return manager.Profile{ID: f.active.ID, Name: "switched", Provider: "antigravity"}, nil
}
func (f *fakeProxySelector) PrepareWorkerTurn(_ context.Context, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active.ID, nil
}
func (f *fakeProxySelector) WorkerHistoryHome(_ context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active.Home, nil
}
func (f *fakeProxySelector) WorkerTargetForFamily(_ context.Context, _ string) (manager.WorkerTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active, nil
}
func (f *fakeProxySelector) ReportWorkerQuota(_ context.Context, _ manager.WorkerTarget) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.quotaCalls++
	if f.next != nil {
		f.active = *f.next
		f.next = nil
	}
	return nil
}
func (f *fakeProxySelector) ReportWorkerOutcome(_ context.Context, _ manager.WorkerTarget, health string, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outcomes = append(f.outcomes, health)
	return nil
}
func (f *fakeProxySelector) ScheduleWorkerRecheck(_ context.Context, _ manager.WorkerTarget) error {
	return nil
}
func (f *fakeProxySelector) DashboardSnapshot(context.Context) (manager.DashboardSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return manager.DashboardSnapshot{
		Profiles: []manager.Profile{{ID: f.active.ID, Name: "active", Provider: "antigravity", Active: true, Enabled: true, Health: "ready"}},
	}, nil
}
func (f *fakeProxySelector) CheckUsageByID(context.Context, string) (manager.Profile, error) {
	return manager.Profile{}, nil
}

func TestCloudCodeProxyForwardsToolsAndRewritesTokenAndProject(t *testing.T) {
	var gotAuth, gotTrack string
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-profile-1"}`))
		case "/v1internal:streamGenerateContent":
			gotAuth = r.Header.Get("Authorization")
			gotTrack = r.Header.Get("X-Aicode-Account-Track")
			data, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(data, &gotBody)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"edit_file\",\"args\":{\"Path\":\"a.go\"}}}]}}]}}\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	sel := &fakeProxySelector{active: manager.WorkerTarget{ID: "p1", Home: "/home/p1", CredentialVersion: "v1", Activation: 1}}
	proxy := NewCloudCodeProxy(sel)
	proxy.Upstream = upstream.URL
	proxy.AllowedHost = "127.0.0.1:9999"
	future := time.Now().UTC().Add(time.Hour)
	proxy.LoadToken = func(home string) (antigravity.AccessToken, error) {
		return antigravity.AccessToken{Token: "tok-p1", Expiry: &future}, nil
	}

	reqBody := []byte(`{"model":"gemini-helium-high","project":"frontend-project","request":{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\nedit\n</USER_REQUEST>"}]}],"tools":[{"functionDeclarations":[{"name":"edit_file"}]}]}}`)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9999/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(reqBody))
	req.Host = "127.0.0.1:9999"
	req.Header.Set("Authorization", "Bearer frontend-stale-token")
	req.Header.Set("X-Aicode-Account-Track", "consumer")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	proxy.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer tok-p1" {
		t.Fatalf("Authorization = %q, want Bearer tok-p1", gotAuth)
	}
	if gotTrack != "consumer" {
		t.Fatalf("expected X-Aicode-Account-Track forwarded as consumer, got %q", gotTrack)
	}
	if gotBody["project"] != "proj-profile-1" {
		t.Fatalf("project = %v, want proj-profile-1", gotBody["project"])
	}
	inner := gotBody["request"].(map[string]any)
	if _, ok := inner["tools"]; !ok {
		t.Fatalf("expected tools preserved in forwarded request: %v", inner)
	}
	if !strings.Contains(rec.Body.String(), `"functionCall"`) {
		t.Fatalf("expected native functionCall streamed back, got %s", rec.Body.String())
	}
}

func TestCloudCodeProxyFailsOverOnQuota429(t *testing.T) {
	var seenAuth []string
	var seenProj []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			if r.Header.Get("Authorization") == "Bearer tok-1" {
				_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-1"}`))
			} else {
				_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-2"}`))
			}
		case "/v1internal:streamGenerateContent":
			data, _ := io.ReadAll(r.Body)
			var doc map[string]any
			_ = json.Unmarshal(data, &doc)
			seenAuth = append(seenAuth, r.Header.Get("Authorization"))
			seenProj = append(seenProj, doc["project"].(string))
			if r.Header.Get("Authorization") == "Bearer tok-1" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource exhausted"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok-from-2\"}]}}]}}\n\n"))
		}
	}))
	defer upstream.Close()

	sel := &fakeProxySelector{
		active: manager.WorkerTarget{ID: "p1", Home: "/home/p1", CredentialVersion: "v1", Activation: 1},
		next:   &manager.WorkerTarget{ID: "p2", Home: "/home/p2", CredentialVersion: "v2", Activation: 2},
	}
	proxy := NewCloudCodeProxy(sel)
	proxy.Upstream = upstream.URL
	future := time.Now().UTC().Add(time.Hour)
	proxy.LoadToken = func(home string) (antigravity.AccessToken, error) {
		if home == "/home/p1" {
			return antigravity.AccessToken{Token: "tok-1", Expiry: &future}, nil
		}
		return antigravity.AccessToken{Token: "tok-2", Expiry: &future}, nil
	}

	reqBody := []byte(`{"model":"gemini-helium-high","project":"old","request":{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}]}]}}`)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if sel.quotaCalls != 1 {
		t.Fatalf("quotaCalls = %d, want 1", sel.quotaCalls)
	}
	if strings.Join(seenAuth, ",") != "Bearer tok-1,Bearer tok-2" {
		t.Fatalf("seenAuth = %v", seenAuth)
	}
	if strings.Join(seenProj, ",") != "proj-1,proj-2" {
		t.Fatalf("seenProj = %v", seenProj)
	}
	if !strings.Contains(rec.Body.String(), "ok-from-2") {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestCloudCodeProxyDoesNotFailOverOnCapacity429(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1internal:loadCodeAssist" {
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-1"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":429,"message":"No capacity available","details":[{"reason":"MODEL_CAPACITY_EXHAUSTED"}]}}`))
	}))
	defer upstream.Close()

	sel := &fakeProxySelector{
		active: manager.WorkerTarget{ID: "p1", Home: "/home/p1", CredentialVersion: "v1", Activation: 1},
		next:   &manager.WorkerTarget{ID: "p2", Home: "/home/p2", CredentialVersion: "v2", Activation: 2},
	}
	proxy := NewCloudCodeProxy(sel)
	proxy.Upstream = upstream.URL
	future := time.Now().UTC().Add(time.Hour)
	proxy.LoadToken = func(home string) (antigravity.AccessToken, error) {
		return antigravity.AccessToken{Token: "tok-1", Expiry: &future}, nil
	}

	reqBody := []byte(`{"model":"gemini-helium-high","project":"old","request":{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}]}]}}`)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if sel.quotaCalls != 0 {
		t.Fatalf("expected no quota failover on capacity error, got %d", sel.quotaCalls)
	}
}

func TestCloudCodeProxyRefreshesTokenOn401(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1internal:loadCodeAssist" {
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-1"}`))
			return
		}
		calls++
		if r.Header.Get("Authorization") == "Bearer expired" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"UNAUTHENTICATED"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"refreshed-ok\"}]}}]}}\n\n"))
	}))
	defer upstream.Close()

	sel := &fakeProxySelector{active: manager.WorkerTarget{ID: "p1", Home: "/home/p1", CredentialVersion: "v1", Activation: 1}}
	proxy := NewCloudCodeProxy(sel)
	proxy.Upstream = upstream.URL
	future := time.Now().UTC().Add(time.Hour)
	refreshed := false
	proxy.LoadToken = func(home string) (antigravity.AccessToken, error) {
		return antigravity.AccessToken{Token: "expired", Expiry: &future}, nil
	}
	proxy.RefreshToken = func(ctx context.Context, home string) (antigravity.AccessToken, error) {
		refreshed = true
		return antigravity.AccessToken{Token: "fresh", Expiry: &future}, nil
	}

	reqBody := []byte(`{"model":"gemini-helium-high","project":"old","request":{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}]}]}}`)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !refreshed || calls != 2 {
		t.Fatalf("status=%d refreshed=%v calls=%d body=%s", rec.Code, refreshed, calls, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "refreshed-ok") {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestCloudCodeProxyHandlesLocalCommandWithoutUpstream(t *testing.T) {
	upstreamHit := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHit = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	sel := &fakeProxySelector{active: manager.WorkerTarget{ID: "p1", Home: "/home/p1", CredentialVersion: "v1", Activation: 1}}
	proxy := NewCloudCodeProxy(sel)
	proxy.Upstream = upstream.URL

	reqBody := []byte(`{"model":"gemini-helium-high","project":"p","request":{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\n//zai status\n</USER_REQUEST>"}]}]}}`)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if upstreamHit {
		t.Fatal("local //zai command must not contact upstream")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "[zai local]") {
		t.Fatalf("expected [zai local] reply, got %s", rec.Body.String())
	}
}

func TestCloudCodeProxyRejectsForeignHostAndUnknownPath(t *testing.T) {
	proxy := NewCloudCodeProxy(&fakeProxySelector{})
	proxy.AllowedHost = "127.0.0.1:1234"

	req := httptest.NewRequest(http.MethodPost, "http://evil.example/v1internal:loadCodeAssist", nil)
	req.Host = "evil.example"
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign host, got %d", rec.Code)
	}

	req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:1234/other", nil)
	req2.Host = "127.0.0.1:1234"
	rec2 := httptest.NewRecorder()
	proxy.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown path, got %d", rec2.Code)
	}
}

func TestReplaceJSONProjectPreservesExactBytes(t *testing.T) {
	// Nested "project" inside request, HTML chars, key order, and 64-bit integer must stay untouched.
	orig := `{"request":{"project":"nested-keep","id":9007199254740993,"text":"<USER_REQUEST>\na && b -> c\n</USER_REQUEST>"},"project":"old-proj","model":"gemini-helium-high"}`
	got := string(replaceJSONProject([]byte(orig), "new-proj"))
	want := `{"request":{"project":"nested-keep","id":9007199254740993,"text":"<USER_REQUEST>\na && b -> c\n</USER_REQUEST>"},"project":"new-proj","model":"gemini-helium-high"}`
	if got != want {
		t.Fatalf("replaceJSONProject mismatch:\n got: %s\nwant: %s", got, want)
	}

	// Unchanged project returns identical bytes without escaping or reordering.
	same := replaceJSONProject([]byte(orig), "old-proj")
	if string(same) != orig {
		t.Fatalf("expected identical bytes when project matches:\n got: %s\nwant: %s", same, orig)
	}
}

func TestCopyForwardAndResponseHeaders(t *testing.T) {
	src := http.Header{}
	src.Set("Authorization", "Bearer secret")
	src.Set("Cookie", "sid=abc")
	src.Set("Host", "127.0.0.1:1234")
	src.Set("Accept-Encoding", "gzip")
	src.Set("Connection", "keep-alive, X-Custom-Hop")
	src.Set("X-Custom-Hop", "drop-me")
	src.Set("X-Aicode-Account-Track", "consumer")
	src.Set("X-Goog-Api-Client", "gl-go/1.25")
	src.Set("User-Agent", "antigravity/cli/1.6.7")

	dst := http.Header{}
	copyForwardHeaders(dst, src)
	for _, stripped := range []string{"Authorization", "Cookie", "Host", "Accept-Encoding", "Connection", "X-Custom-Hop"} {
		if dst.Get(stripped) != "" {
			t.Fatalf("expected request header %q stripped, got %q", stripped, dst.Get(stripped))
		}
	}
	for k, want := range map[string]string{
		"X-Aicode-Account-Track": "consumer",
		"X-Goog-Api-Client":      "gl-go/1.25",
		"User-Agent":             "antigravity/cli/1.6.7",
	} {
		if dst.Get(k) != want {
			t.Fatalf("request header %q = %q, want %q", k, dst.Get(k), want)
		}
	}

	rsrc := http.Header{}
	rsrc.Set("Content-Type", "text/event-stream")
	rsrc.Set("Retry-After", "12")
	rsrc.Set("X-Request-Id", "req-1")
	rsrc.Set("Content-Encoding", "gzip")
	rsrc.Set("Content-Length", "999")
	rsrc.Set("Connection", "close")
	rdst := http.Header{}
	copyResponseHeaders(rdst, rsrc)
	if rdst.Get("Retry-After") != "12" || rdst.Get("Content-Type") != "text/event-stream" || rdst.Get("X-Request-Id") != "req-1" {
		t.Fatalf("missing forwarded response headers: %v", rdst)
	}
	for _, stripped := range []string{"Content-Encoding", "Content-Length", "Connection"} {
		if rdst.Get(stripped) != "" {
			t.Fatalf("expected response header %q stripped, got %q", stripped, rdst.Get(stripped))
		}
	}
}

func TestCloudCodeProxyStopsFailoverWhenNextProjectLookupFails(t *testing.T) {
	var genCalls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			if r.Header.Get("Authorization") == "Bearer tok-1" {
				_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-1"}`))
				return
			}
			// B's project lookup fails.
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":500,"message":"lookup failed"}}`))
		case "/v1internal:streamGenerateContent":
			data, _ := io.ReadAll(r.Body)
			var doc map[string]any
			_ = json.Unmarshal(data, &doc)
			genCalls = append(genCalls, r.Header.Get("Authorization")+"|"+doc["project"].(string))
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource exhausted"}}`))
		}
	}))
	defer upstream.Close()

	sel := &fakeProxySelector{
		active: manager.WorkerTarget{ID: "p1", Home: "/home/p1", CredentialVersion: "v1", Activation: 1},
		next:   &manager.WorkerTarget{ID: "p2", Home: "/home/p2", CredentialVersion: "v2", Activation: 2},
	}
	proxy := NewCloudCodeProxy(sel)
	proxy.Upstream = upstream.URL
	future := time.Now().UTC().Add(time.Hour)
	proxy.LoadToken = func(home string) (antigravity.AccessToken, error) {
		if home == "/home/p1" {
			return antigravity.AccessToken{Token: "tok-1", Expiry: &future}, nil
		}
		return antigravity.AccessToken{Token: "tok-2", Expiry: &future}, nil
	}

	reqBody := []byte(`{"model":"gemini-helium-high","project":"proj-1","request":{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}]}]}}`)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 when next profile project lookup fails", rec.Code)
	}
	if len(genCalls) != 1 || genCalls[0] != "Bearer tok-1|proj-1" {
		t.Fatalf("expected B never sent with A's project, got genCalls=%v", genCalls)
	}
}

func TestCloudCodeProxyStripsLocalCommandsAndRepliesFromHistory(t *testing.T) {
	var forwarded string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1internal:loadCodeAssist" {
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-1"}`))
			return
		}
		data, _ := io.ReadAll(r.Body)
		forwarded = string(data)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]}}]}}\n\n"))
	}))
	defer upstream.Close()

	sel := &fakeProxySelector{active: manager.WorkerTarget{ID: "p1", Home: "/home/p1", CredentialVersion: "v1", Activation: 1}}
	proxy := NewCloudCodeProxy(sel)
	proxy.Upstream = upstream.URL
	future := time.Now().UTC().Add(time.Hour)
	proxy.LoadToken = func(home string) (antigravity.AccessToken, error) {
		return antigravity.AccessToken{Token: "tok-1", Expiry: &future}, nil
	}

	reqBody := []byte(`{"model":"gemini-helium-high","project":"proj-1","request":{"contents":[` +
		`{"role":"user","parts":[{"text":"<USER_REQUEST>\n//zai list\n</USER_REQUEST>"}]},` +
		`{"role":"model","parts":[{"text":"[zai local] profiles: a, b"}]},` +
		`{"role":"user","parts":[{"text":"<USER_REQUEST>\nhello <world> & friends\n</USER_REQUEST>"}]}` +
		`]}}`)
	req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(forwarded, "//zai list") || strings.Contains(forwarded, "[zai local]") {
		t.Fatalf("local command/reply leaked upstream: %s", forwarded)
	}
	if !strings.Contains(forwarded, "<USER_REQUEST>\\nhello <world> & friends\\n</USER_REQUEST>") {
		t.Fatalf("ordinary user turn missing or HTML-escaped: %s", forwarded)
	}
}
