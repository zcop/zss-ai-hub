package antigravity

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity/worker"
	"zss.local/zai/internal/relay/commands"
	"zss.local/zai/internal/relay/commands/syntax"
)

// GeminiBackend runs one selected native AGY worker turn. It must keep
// provider credentials and profile homes behind this interface. The gateway
// supplies a sink that pauses only for a decision answer.
type GeminiBackend interface {
	RunGeminiTurn(context.Context, GeminiRequest, worker.EventSink) (worker.Result, error)
}

// ManagerGeminiBackend adapts the manager's native worker selector to the
// Gemini HTTP frontend. The frontend owns its conversation ID while the
// worker keeps the corresponding private history in the selected profile.
type ManagerGeminiBackend struct {
	Selector  Selector
	Workspace string

	mu          sync.Mutex
	sessions    map[string]*workerTurns
	janitorStop chan struct{}
	janitorDone chan struct{}
	closeOnce   sync.Once
}

const (
	managerGeminiSessionIdle  = 10 * time.Minute
	managerGeminiReapInterval = time.Minute
)

// gatewayModelAliases maps model names substituted by Antigravity's gateway-mode
// model resolver back to the native model names that the installed agy CLI
// actually recognizes. When AGY_LLM_GATEWAY_URL is set, agy's client retires
// preview aliases (e.g. "Gemini Helium (Medium)") and substitutes them with
// names like "Gemini 3.1 Pro", which the native worker rejects as unknown.
// Map them back so the turn reaches a model agy can run.
var gatewayModelAliases = map[string]string{
	"Gemini 3.1 Pro": "Gemini Helium (Medium)",
}

// normalizeGatewayModel returns a gateway-substituted model name mapped back
// to a native agy model. Unknown names pass through unchanged.
func normalizeGatewayModel(model string) string {
	if mapped, ok := gatewayModelAliases[model]; ok {
		return mapped
	}
	return model
}

func NewManagerGeminiBackend(selector Selector, workspace string) *ManagerGeminiBackend {
	b := &ManagerGeminiBackend{
		Selector:    selector,
		Workspace:   workspace,
		sessions:    make(map[string]*workerTurns),
		janitorStop: make(chan struct{}),
		janitorDone: make(chan struct{}),
	}
	go b.reapLoop()
	return b
}

func (b *ManagerGeminiBackend) RunGeminiTurn(ctx context.Context, request GeminiRequest, sink worker.EventSink) (worker.Result, error) {
	if b == nil || b.Selector == nil {
		return worker.Result{}, errors.New("Antigravity manager backend is unavailable")
	}
	if !worker.ValidID(request.Conversation) {
		return worker.Result{}, errors.New("AGY request has an invalid conversation ID")
	}
	b.reapIdle(time.Now().UTC())
	b.mu.Lock()
	turns := b.sessions[request.Conversation]
	if turns == nil {
		// A saved backend ID lets a restarted relay resume the private worker
		// history. New frontend conversations start an unbound worker session.
		backendConversation := ""
		if lookup, ok := b.Selector.(interface {
			WorkerConversation(context.Context, string) (string, error)
		}); ok {
			var lookupErr error
			backendConversation, lookupErr = lookup.WorkerConversation(ctx, request.Conversation)
			if lookupErr != nil {
				b.mu.Unlock()
				return worker.Result{}, lookupErr
			}
		}
		turns = newWorkerTurns(ctx, b.Selector, b.Workspace, normalizeGatewayModel(request.Model), backendConversation, request.Conversation, true)
		b.sessions[request.Conversation] = turns
	}
	turns.model = normalizeGatewayModel(request.Model)
	turns.active.Add(1)
	turns.lastUsed.Store(time.Now().UTC().UnixNano())
	b.mu.Unlock()
	defer func() {
		turns.active.Add(-1)
		turns.lastUsed.Store(time.Now().UTC().UnixNano())
	}()
	if line, ok := syntax.Match(request.Prompt); ok {
		local := commands.Handler{
			Catalog: b.Selector, Provider: "antigravity", AuthMode: "google_oauth", Label: "Antigravity",
			Switch: b.Selector.SwitchReady, Acknowledge: turns.acknowledge,
		}
		return worker.Result{Conversation: request.Conversation, Response: syntax.ReplyMarker + " " + local.Run(ctx, line)}, nil
	}
	return turns.runStream(ctx, request.Prompt, uuid.NewString(), sink)
}

// AcknowledgeGeminiTurn is called after a successful SSE result has been
// written to the native frontend. Failed or disconnected responses stay in
// the manager journal and require explicit acknowledgement.
func (b *ManagerGeminiBackend) AcknowledgeGeminiTurn(ctx context.Context, session string) error {
	if b == nil {
		return manager.ErrWorkerTurnMissing
	}
	b.mu.Lock()
	turns := b.sessions[session]
	b.mu.Unlock()
	if turns == nil {
		return manager.ErrWorkerTurnMissing
	}
	return turns.acknowledgeTurn(ctx)
}

// CloseGeminiSession releases the worker process associated with a frontend
// conversation after its HTTP turn has completed or failed.
func (b *ManagerGeminiBackend) CloseGeminiSession(id string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	turns := b.sessions[id]
	delete(b.sessions, id)
	b.mu.Unlock()
	if turns != nil {
		turns.session.Close()
	}
}

// Close releases all private worker sessions when the gateway process exits.
func (b *ManagerGeminiBackend) Close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		if b.janitorStop != nil {
			close(b.janitorStop)
			if b.janitorDone != nil {
				<-b.janitorDone
			}
		}
		b.mu.Lock()
		sessions := b.sessions
		b.sessions = make(map[string]*workerTurns)
		b.mu.Unlock()
		for _, turns := range sessions {
			turns.session.Close()
		}
	})
}

func (b *ManagerGeminiBackend) reapLoop() {
	ticker := time.NewTicker(managerGeminiReapInterval)
	defer ticker.Stop()
	defer close(b.janitorDone)
	for {
		select {
		case <-ticker.C:
			b.reapIdle(time.Now().UTC())
		case <-b.janitorStop:
			return
		}
	}
}

func (b *ManagerGeminiBackend) reapIdle(now time.Time) {
	if b == nil {
		return
	}
	var stale []*workerTurns
	b.mu.Lock()
	for id, turns := range b.sessions {
		if turns.active.Load() != 0 {
			continue
		}
		last := turns.lastUsed.Load()
		if last == 0 || now.Sub(time.Unix(0, last)) < managerGeminiSessionIdle {
			continue
		}
		delete(b.sessions, id)
		stale = append(stale, turns)
	}
	b.mu.Unlock()
	for _, turns := range stale {
		turns.session.Close()
	}
}

// ListenGeminiGateway opens an authenticated loopback listener. The caller
// should run ServeGeminiGateway in a goroutine and close it with the context.
func ListenGeminiGateway() (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:0")
}

// ServeGeminiGateway serves the native AGY Gemini endpoint until ctx is
// canceled or the listener fails. The listener is always closed on return.
func ServeGeminiGateway(ctx context.Context, listener net.Listener, backend GeminiBackend, token string) error {
	if listener == nil {
		return errors.New("AGY gateway listener is nil")
	}
	if token == "" {
		return errors.New("AGY gateway token is empty")
	}
	gateway := NewGeminiGateway(backend, token)
	gateway.setContext(ctx)
	server := &http.Server{Handler: gateway, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer listener.Close()
	defer gateway.Close()
	if closer, ok := backend.(interface{ Close() }); ok {
		defer closer.Close()
	}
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
	return fmt.Errorf("AGY gateway stopped: %w", err)
}

type gatewayDecision struct {
	kind      string
	answer    chan string
	cancel    chan struct{}
	callID    string
	signature string
	once      sync.Once
	answered  atomic.Bool
}

const gatewayDecisionTimeout = 10 * time.Minute

type gatewaySession struct {
	ctx    context.Context
	cancel context.CancelFunc
	events chan worker.Event

	mu       sync.Mutex
	pending  *gatewayDecision
	finished bool
	reply    strings.Builder
}

// GeminiGateway is an authenticated loopback handler for AGY's native
// Gemini HTTP/SSE frontend. A session survives the first HTTP request while a
// picker is displayed, allowing AGY's callback request to submit the answer.
type GeminiGateway struct {
	Backend GeminiBackend
	Token   string
	base    context.Context

	mu       sync.Mutex
	sessions map[string]*gatewaySession
}

func NewGeminiGateway(backend GeminiBackend, token string) *GeminiGateway {
	return &GeminiGateway{Backend: backend, Token: token, base: context.Background(), sessions: make(map[string]*gatewaySession)}
}

func (g *GeminiGateway) setContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	g.base = ctx
}

// Close cancels all frontend sessions, including an ACP worker paused on a
// picker. It is called when the local HTTP server shuts down.
func (g *GeminiGateway) Close() {
	g.mu.Lock()
	sessions := make([]*gatewaySession, 0, len(g.sessions))
	for _, session := range g.sessions {
		sessions = append(sessions, session)
	}
	g.sessions = make(map[string]*gatewaySession)
	g.mu.Unlock()
	for _, session := range sessions {
		g.finishSession(session)
	}
}

func (g *GeminiGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// AGY's gateway-mode model discovery performs a GET on /v1/models. Serve
	// the models that this relay can actually run so the frontend advertises
	// and selects them instead of falling back to the built-in catalog, which
	// retires preview aliases like "Gemini Helium (High)" into "Gemini 3.1 Pro".
	if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
		if g.Token != "" && !g.authorized(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		type modelEntry struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		}
		models := []string{
			"gemini-helium-high", "gemini-helium-xhigh", "gemini-helium-medium", "gemini-helium-low",
			"gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-low",
		}
		entries := make([]modelEntry, 0, len(models))
		for _, id := range models {
			entries = append(entries, modelEntry{ID: id, Object: "model", Created: 0, OwnedBy: "google"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": entries})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if g.Backend == nil {
		http.Error(w, "AGY backend is unavailable", http.StatusServiceUnavailable)
		return
	}
	if g.Token != "" && !g.authorized(r) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	body := http.MaxBytesReader(w, r.Body, GeminiMaxRequestBytes+1)
	data, err := io.ReadAll(body)
	if err != nil {
		http.Error(w, "invalid AGY request", http.StatusBadRequest)
		return
	}
	if len(data) > GeminiMaxRequestBytes {
		http.Error(w, "AGY request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	request, err := ParseGeminiRequest(r.URL.Path, data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if request.Answer != "" || request.CancelDecision {
		g.answer(w, r, request)
		return
	}
	g.start(w, r, request)
}

func (g *GeminiGateway) authorized(r *http.Request) bool {
	want := []byte(g.Token)
	for _, got := range []string{r.Header.Get("x-goog-api-key"), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")} {
		if subtle.ConstantTimeCompare([]byte(got), want) == 1 {
			return true
		}
	}
	return false
}

func (g *GeminiGateway) start(w http.ResponseWriter, r *http.Request, request GeminiRequest) {
	g.mu.Lock()
	if _, exists := g.sessions[request.Conversation]; exists {
		g.mu.Unlock()
		http.Error(w, "AGY conversation already has an active request", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithCancel(g.base)
	session := &gatewaySession{ctx: ctx, cancel: cancel, events: make(chan worker.Event, 32)}
	g.sessions[request.Conversation] = session
	g.mu.Unlock()
	g.run(session, request)
	g.stream(w, r, request.Conversation, session)
}

func (g *GeminiGateway) run(session *gatewaySession, request GeminiRequest) {
	go func() {
		defer close(session.events)
		sink := func(ctx context.Context, event worker.Event) (string, error) {
			if event.Kind != "question" && event.Kind != "permission" {
				if !g.emit(session, event) {
					if ctx.Err() != nil {
						return "", ctx.Err()
					}
					return "", session.ctx.Err()
				}
				return "", nil
			}
			decision := &gatewayDecision{kind: event.Kind, answer: make(chan string, 1), cancel: make(chan struct{})}
			decision.callID = uuid.NewString()
			callUUID, _ := uuid.Parse(decision.callID)
			decision.signature = base64.StdEncoding.EncodeToString(callUUID[:])
			event.ToolCallID = decision.callID
			session.mu.Lock()
			if session.pending != nil {
				session.mu.Unlock()
				return "", errors.New("multiple AGY decisions are pending")
			}
			session.pending = decision
			session.mu.Unlock()
			timer := time.AfterFunc(gatewayDecisionTimeout, func() {
				decision.once.Do(func() { close(decision.cancel) })
				g.finish(request.Conversation, session)
			})
			defer func() {
				// A picker is allowed to span two HTTP requests, but an abandoned
				// client must not leave an ACP process blocked forever.
				timer.Stop()
				session.mu.Lock()
				if session.pending == decision {
					session.pending = nil
				}
				session.mu.Unlock()
			}()
			select {
			case session.events <- event:
			case <-ctx.Done():
				return "", ctx.Err()
			case <-session.ctx.Done():
				return "", session.ctx.Err()
			}
			select {
			case answer := <-decision.answer:
				if session.ctx.Err() != nil {
					return "", session.ctx.Err()
				}
				if answer == "" {
					return "", errors.New("AGY decision answer is empty")
				}
				return answer, nil
			case <-decision.cancel:
				return "", errors.New("AGY decision cancelled")
			case <-ctx.Done():
				return "", ctx.Err()
			case <-session.ctx.Done():
				return "", session.ctx.Err()
			}
		}
		result, err := g.Backend.RunGeminiTurn(session.ctx, request, sink)
		if err != nil {
			g.emit(session, worker.Event{Kind: "error", Text: gatewayWorkerError(err)})
			return
		}
		g.emit(session, worker.Event{Kind: "result", Conversation: result.Conversation, Text: g.finalText(session, result.Response), Status: "SUCCESS"})
	}()
}

func gatewayWorkerError(err error) string {
	if err == nil {
		return "The Antigravity worker could not complete this turn."
	}
	var turnErr *worker.TurnError
	if errors.As(err, &turnErr) {
		return turnErr.Error()
	}
	switch {
	case errors.Is(err, worker.ErrQuotaRejected):
		return "Antigravity quota rejected this turn. Check usage in ZAI before retrying."
	case errors.Is(err, manager.ErrWorkerLoginRequired):
		return "Re-login required. Sign in again in ZAI before retrying."
	case errors.Is(err, manager.ErrWorkerVerificationRequired):
		return "Google verification required. Verify the account and refresh it in ZAI before retrying."
	case errors.Is(err, manager.ErrWorkerFamilyHeld):
		return "This Antigravity model family is on hold. Choose another profile or model in ZAI."
	case errors.Is(err, manager.ErrWorkerTurnPending):
		return "A previous Antigravity turn needs acknowledgement. Use //zai acknowledge after reviewing the conversation."
	case errors.Is(err, worker.ErrWorkerStart):
		return "Could not start the Antigravity worker. Check the CLI and workspace."
	case errors.Is(err, worker.ErrHistory):
		return "This Antigravity conversation is unavailable in the selected profile. Switch back or start a new chat."
	default:
		return "The Antigravity worker could not complete this turn."
	}
}

func (g *GeminiGateway) finalText(session *gatewaySession, reply string) string {
	session.mu.Lock()
	streamed := session.reply.String()
	session.mu.Unlock()
	if streamed == "" || reply == "" {
		return reply
	}
	if strings.HasPrefix(reply, streamed) {
		return reply[len(streamed):]
	}
	if strings.HasSuffix(streamed, reply) {
		return ""
	}
	return "\n" + reply
}

func (g *GeminiGateway) emit(session *gatewaySession, event worker.Event) bool {
	if event.Kind == "text" && event.Text != "" {
		session.mu.Lock()
		session.reply.WriteString(event.Text)
		session.mu.Unlock()
	}
	select {
	case session.events <- event:
		return true
	case <-session.ctx.Done():
		return false
	}
}

func (g *GeminiGateway) answer(w http.ResponseWriter, r *http.Request, request GeminiRequest) {
	g.mu.Lock()
	session := g.sessions[request.Conversation]
	g.mu.Unlock()
	if session == nil {
		http.Error(w, "AGY decision is no longer pending", http.StatusGone)
		return
	}
	session.mu.Lock()
	decision := session.pending
	session.mu.Unlock()
	if decision == nil {
		http.Error(w, "AGY decision is no longer pending", http.StatusConflict)
		return
	}
	if request.AnswerID != "" && request.AnswerID != decision.callID {
		http.Error(w, "AGY decision belongs to another request", http.StatusConflict)
		return
	}
	if request.AnswerSignature != "" && request.AnswerSignature != decision.signature {
		http.Error(w, "AGY decision signature does not match", http.StatusConflict)
		return
	}
	if request.AnswerID == "" && request.AnswerSignature == "" {
		http.Error(w, "AGY decision callback is missing correlation metadata", http.StatusConflict)
		return
	}
	if session.ctx.Err() != nil || !decision.answered.CompareAndSwap(false, true) {
		http.Error(w, "AGY decision is no longer pending", http.StatusConflict)
		return
	}
	if request.CancelDecision {
		if decision.kind == "permission" {
			select {
			case decision.answer <- "reject_once":
			case <-r.Context().Done():
				decision.answered.Store(false)
				http.Error(w, "AGY request cancelled", http.StatusRequestTimeout)
				return
			}
			g.stream(w, r, request.Conversation, session)
			return
		}
		decision.once.Do(func() { close(decision.cancel) })
		g.stream(w, r, request.Conversation, session)
		return
	}
	answer := request.Answer
	if decision.kind == "permission" {
		answer = normalizePermissionAnswer(answer)
	}
	select {
	case decision.answer <- answer:
	case <-r.Context().Done():
		decision.answered.Store(false)
		http.Error(w, "AGY request cancelled", http.StatusRequestTimeout)
		return
	}
	g.stream(w, r, request.Conversation, session)
}

func normalizePermissionAnswer(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "allow_once", "allow once", "1":
		return "allow_once"
	case "reject_once", "deny", "2":
		return "reject_once"
	}
	if strings.Contains(s, "reject_once") || strings.Contains(s, "deny") || strings.Contains(s, "skip") {
		return "reject_once"
	}
	if strings.Contains(s, "allow_once") || strings.Contains(s, "allow once") {
		return "allow_once"
	}
	return "reject_once"
}

func (g *GeminiGateway) stream(w http.ResponseWriter, r *http.Request, id string, session *gatewaySession) {
	out := NewGeminiStream(w)
	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case event, ok := <-session.events:
			if !ok {
				g.finish(id, session)
				return
			}
			if event.Kind == "error" {
				message := event.Text
				if message == "" {
					message = gatewayWorkerError(nil)
				}
				// A Gemini error chunk makes the native frontend create a
				// second plain-text recovery turn. A final text candidate keeps
				// the failure visible without replaying a worker turn.
				_ = out.Event(worker.Event{Kind: "result", Text: "[ZAI] " + message}, true)
				g.finish(id, session)
				return
			}
			if err := out.Event(event, event.Kind == "result"); err != nil {
				session.cancel()
				g.finish(id, session)
				return
			}
			if event.Kind == "question" || event.Kind == "permission" || event.Kind == "result" {
				if event.Kind == "result" {
					if acknowledger, ok := g.Backend.(interface {
						AcknowledgeGeminiTurn(context.Context, string) error
					}); ok {
						_ = acknowledger.AcknowledgeGeminiTurn(r.Context(), id)
					}
					g.finish(id, session)
				}
				return
			}
		case <-r.Context().Done():
			// A picker intentionally outlives the first HTTP request. For a
			// normal stream, canceling the client must stop the worker.
			session.mu.Lock()
			pending := session.pending != nil
			session.mu.Unlock()
			if !pending {
				g.finish(id, session)
			}
			return
		case <-keepalive.C:
			if err := out.KeepAlive(); err != nil {
				session.cancel()
				g.finish(id, session)
				return
			}
		}
	}
}

func (g *GeminiGateway) finish(id string, session *gatewaySession) {
	g.mu.Lock()
	if g.sessions[id] == session {
		delete(g.sessions, id)
	}
	g.mu.Unlock()
	g.finishSession(session)
}

func (g *GeminiGateway) finishSession(session *gatewaySession) {
	session.mu.Lock()
	pending := session.pending
	session.pending = nil
	session.mu.Unlock()
	if pending != nil {
		pending.once.Do(func() { close(pending.cancel) })
	}
	session.cancel()
}
