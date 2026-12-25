//go:build linux || darwin || windows

package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	acpMaxLine       = 64 << 20
	acpMaxText       = 4 << 20
	acpMaxQuestions  = 20
	acpMaxQuestion   = 16 << 10
	acpMaxToolDetail = 3500
)

// acpProcess keeps the same process lifetime and OS isolation as the existing
// stream-json worker. The embedded native process supplies platform-specific
// process-group and job-object handling.
type acpProcess struct {
	*nativeProcess
	cfg               Config
	reader            *bufio.Reader
	rpcID             int64
	session           string
	setup             bool
	setupMu           sync.Mutex
	writeMu           sync.Mutex
	pendingQuestionID string
}

// StartACP starts AGY's structured Agent Client Protocol transport. It is an
// opt-in worker path. StartNative remains the stream-json fallback.
func StartACP(ctx context.Context, cfg Config) (Process, error) {
	base, err := startProcess(ctx, cfg, []string{"acp", "--stdio", "--process-per-session"})
	if err != nil {
		return nil, err
	}
	p := &acpProcess{nativeProcess: base, cfg: cfg,
		reader: bufio.NewReaderSize(base.stdout, 64<<10)}
	stop := context.AfterFunc(ctx, p.abort)
	err = p.ensureSession(ctx)
	stop()
	if err != nil {
		_ = p.Close()
		return nil, err
	}
	return p, nil
}

// ConversationID returns the ACP session ID once setup has completed.
func (p *acpProcess) ConversationID() string {
	p.setupMu.Lock()
	defer p.setupMu.Unlock()
	return p.session
}

// Turn preserves the Process interface. Since no sink is supplied, every
// question and permission request is denied safely.
func (p *acpProcess) Turn(ctx context.Context, prompt string) (Result, error) {
	return p.TurnStream(ctx, prompt, nil)
}

func (p *acpProcess) TurnStream(ctx context.Context, prompt string, sink EventSink) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(prompt) > acpMaxText || !utf8.ValidString(prompt) || strings.TrimSpace(prompt) == "" {
		return Result{}, errors.New("Antigravity requires a valid UTF-8 prompt of at most 4 MiB")
	}
	if !p.turn.TryLock() {
		return Result{}, ErrConversationBusy
	}
	defer p.turn.Unlock()
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-p.done:
			cancel()
		case <-workCtx.Done():
		}
	}()
	stop := context.AfterFunc(workCtx, p.abort)
	defer stop()
	if err := p.ensureSession(workCtx); err != nil {
		p.abort()
		_ = p.Close()
		return Result{}, err
	}
	current := prompt
	var response strings.Builder
	for round := 0; round < 10; round++ {
		result, answer, err := p.prompt(workCtx, current, sink)
		if err != nil {
			p.abort()
			_ = p.Close()
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			return Result{}, err
		}
		if answer == "" {
			response.WriteString(result.Response)
			result.Response = response.String()
			p.conversation = result.Conversation
			return result, nil
		}
		response.WriteString(result.Response)
		current = answer
	}
	p.abort()
	_ = p.Close()
	return Result{}, ErrWorkerProtocol
}

func (p *acpProcess) ensureSession(ctx context.Context) error {
	p.setupMu.Lock()
	defer p.setupMu.Unlock()
	if p.setup {
		return nil
	}
	if _, err := p.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": 1, "clientCapabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "zai", "version": "0.1"},
	}, nil); err != nil {
		return fmt.Errorf("%w: ACP initialize failed", ErrWorkerStart)
	}
	if err := p.writeJSON(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return fmt.Errorf("%w: ACP initialization failed", ErrWorkerStart)
	}
	var method string
	params := map[string]any{"cwd": p.cfg.Workspace, "mcpServers": []any{}}
	if p.cfg.Conversation != "" {
		method = "session/resume"
		params["sessionId"] = p.cfg.Conversation
	} else {
		method = "session/new"
	}
	result, err := p.rpc(ctx, method, params, nil)
	if err != nil {
		if method == "session/resume" {
			return ErrHistory
		}
		return fmt.Errorf("%w: ACP session setup failed", ErrWorkerStart)
	}
	sessionID := p.cfg.Conversation
	var reply struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(result, &reply); err != nil {
		return fmt.Errorf("%w: invalid ACP session", ErrWorkerStart)
	}
	if reply.SessionID != "" {
		sessionID = reply.SessionID
	}
	if !nativeConversation(sessionID, p.cfg.Conversation) {
		return fmt.Errorf("%w: invalid ACP session", ErrWorkerStart)
	}
	p.session = sessionID
	if p.cfg.Model != "" {
		if _, err := p.rpc(ctx, "session/set_model", map[string]any{"sessionId": p.session, "modelId": p.cfg.Model}, nil); err != nil {
			return fmt.Errorf("%w: ACP model setup failed", ErrWorkerStart)
		}
	}
	p.setup = true
	return nil
}

// prompt sends one ACP prompt and returns an answer when a question is
// pending. The next prompt in TurnStream is the selected answer.
func (p *acpProcess) prompt(ctx context.Context, promptText string, sink EventSink) (Result, string, error) {
	if len(promptText) > acpMaxText || !utf8.ValidString(promptText) {
		return Result{}, "", ErrWorkerProtocol
	}
	id := p.nextRPC()
	if err := p.writeJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/prompt", "params": map[string]any{
		"sessionId": p.session, "prompt": []map[string]string{{"type": "text", "text": promptText}},
	}}); err != nil {
		return Result{}, "", ErrWorkerStream
	}
	var answer string
	var responseText strings.Builder
	var questionID string
	var pendingQuestion *Event
	expectedCompletion := p.pendingQuestionID
	completedQuestion := expectedCompletion == ""
	p.pendingQuestionID = ""
	for {
		line, err := p.readLine(ctx)
		if err != nil {
			return Result{}, "", err
		}
		var envelope struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string          `json:"sessionId"`
				Update    json.RawMessage `json:"update"`
				ToolCall  json.RawMessage `json:"toolCall"`
				Options   json.RawMessage `json:"options"`
			} `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if !utf8.Valid(line) || json.Unmarshal(line, &envelope) != nil {
			return Result{}, "", ErrWorkerProtocol
		}
		if envelope.Method == "" && len(envelope.ID) != 0 && !rpcID(envelope.ID, id) {
			return Result{}, "", ErrWorkerProtocol
		}
		if envelope.Error != nil {
			return Result{}, "", acpError(envelope.Error.Message)
		}
		if envelope.Method == "session/request_permission" {
			if err := p.respondPermission(ctx, envelope.ID, envelope.Params.SessionID, envelope.Params.ToolCall, envelope.Params.Options, sink); err != nil {
				return Result{}, "", err
			}
			continue
		}
		if envelope.Method == "session/update" {
			if envelope.Params.SessionID != p.session {
				return Result{}, "", ErrWorkerMismatch
			}
			ev, err := ParseACPEvent(line)
			if err != nil {
				return Result{}, "", err
			}
			if ev.Kind == "" {
				continue
			}
			if ev.Kind == "question" && ev.Status == "in_progress" && questionID == "" {
				questionID = ev.ToolCallID
				copy := ev
				pendingQuestion = &copy
				continue
			}
			if ev.Kind == "tool" && ev.Status == "pending" && questionID != "" && ev.ToolCallID == questionID {
				ev.Kind = "question"
				if pendingQuestion != nil {
					ev.Questions = pendingQuestion.Questions
					pendingQuestion.Status = "pending"
				}
			}
			if ev.Kind == "tool" && ev.Status == "completed" && expectedCompletion != "" && ev.ToolCallID == expectedCompletion {
				completedQuestion = true
			}
			if ev.Kind == "question" && ev.Status == "completed" && expectedCompletion != "" && ev.ToolCallID == expectedCompletion {
				completedQuestion = true
			}
			if ev.Kind == "question" && ev.Status == "pending" {
				if questionID == "" {
					questionID = ev.ToolCallID
					copy := ev
					pendingQuestion = &copy
				} else if pendingQuestion != nil {
					pendingQuestion.Questions = ev.Questions
					pendingQuestion.Status = "pending"
				}
				continue
			}
			if ev.Conversation == "" {
				ev.Conversation = p.session
			}
			if ev.Kind == "thinking" {
				ev.Text = ""
			}
			if ev.Kind == "question" {
				continue
			}
			if ev.Kind == "text" && questionID == "" {
				responseText.WriteString(ev.Text)
			}
			if sink != nil && questionID == "" {
				if _, err := sink(ctx, ev); err != nil {
					return Result{}, "", err
				}
			}
			continue
		}
		if len(envelope.ID) == 0 || !rpcID(envelope.ID, id) {
			if envelope.Method == "" {
				return Result{}, "", ErrWorkerProtocol
			}
			continue
		}
		if len(envelope.Result) == 0 {
			return Result{}, "", ErrWorkerProtocol
		}
		var stop struct {
			StopReason string `json:"stopReason"`
		}
		if json.Unmarshal(envelope.Result, &stop) != nil || stop.StopReason == "" {
			return Result{}, "", ErrWorkerProtocol
		}
		if stop.StopReason != "end_turn" {
			return Result{}, "", ErrWorkerFailed
		}
		if expectedCompletion != "" && !completedQuestion {
			return Result{}, "", ErrWorkerProtocol
		}
		if pendingQuestion != nil {
			if sink == nil {
				return Result{}, "", ErrDecisionCancelled
			}
			answer, err = sink(ctx, *pendingQuestion)
			if err != nil || strings.TrimSpace(answer) == "" || len(answer) > acpMaxText || !utf8.ValidString(answer) {
				if err != nil {
					return Result{}, "", err
				}
				return Result{}, "", ErrDecisionCancelled
			}
			p.pendingQuestionID = questionID
		}
		return Result{Conversation: p.session, Response: responseText.String()}, answer, nil
	}
}

func (p *acpProcess) rpc(ctx context.Context, method string, params map[string]any, sink EventSink) (json.RawMessage, error) {
	id := p.nextRPC()
	if err := p.writeJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, ErrWorkerStream
	}
	for {
		line, err := p.readLine(ctx)
		if err != nil {
			return nil, err
		}
		var envelope struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string          `json:"sessionId"`
				ToolCall  json.RawMessage `json:"toolCall"`
				Options   json.RawMessage `json:"options"`
			} `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if !utf8.Valid(line) || json.Unmarshal(line, &envelope) != nil {
			return nil, ErrWorkerProtocol
		}
		if envelope.Method == "session/request_permission" {
			if sink == nil || envelope.Params.SessionID != p.session {
				_ = p.writeJSON(map[string]any{"jsonrpc": "2.0", "id": envelope.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}})
				continue
			}
			// Setup requests are never approved. A turn will receive its own
			// request and can route it through the frontend sink.
			_ = p.writeJSON(map[string]any{"jsonrpc": "2.0", "id": envelope.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}})
			continue
		}
		if envelope.Method == "" && len(envelope.ID) != 0 && !rpcID(envelope.ID, id) {
			return nil, ErrWorkerProtocol
		}
		if len(envelope.ID) == 0 || !rpcID(envelope.ID, id) {
			continue
		}
		if envelope.Error != nil {
			return nil, acpError(envelope.Error.Message)
		}
		if len(envelope.Result) == 0 {
			return nil, ErrWorkerProtocol
		}
		return envelope.Result, nil
	}
}

func (p *acpProcess) nextRPC() int64 {
	p.rpcID++
	return p.rpcID
}

func (p *acpProcess) writeJSON(v any) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return json.NewEncoder(p.stdin).Encode(v)
}

func (p *acpProcess) respondPermission(ctx context.Context, id json.RawMessage, session string, rawCall, rawOptions json.RawMessage, sink EventSink) error {
	if len(id) == 0 || session != p.session {
		return ErrWorkerMismatch
	}
	var call struct {
		ToolCallID string `json:"toolCallId"`
		Name       string `json:"name"`
	}
	if json.Unmarshal(rawCall, &call) != nil || call.ToolCallID == "" || call.Name == "" {
		return p.permissionReply(id, "cancelled", "")
	}
	var options []struct {
		Kind     string `json:"kind"`
		OptionID string `json:"optionId"`
	}
	if json.Unmarshal(rawOptions, &options) != nil || len(options) == 0 {
		return p.permissionReply(id, "cancelled", "")
	}
	ids := make(map[string]string, len(options))
	seenIDs := make(map[string]struct{}, len(options))
	for _, option := range options {
		if (option.Kind != "allow_once" && option.Kind != "reject_once") || option.OptionID == "" {
			return p.permissionReply(id, "cancelled", "")
		}
		if _, exists := seenIDs[option.OptionID]; exists {
			return p.permissionReply(id, "cancelled", "")
		}
		seenIDs[option.OptionID] = struct{}{}
		if _, exists := ids[option.Kind]; exists {
			return p.permissionReply(id, "cancelled", "")
		}
		ids[option.Kind] = option.OptionID
	}
	decision := ""
	if sink != nil {
		event := Event{Kind: "permission", Conversation: session, ToolCallID: call.ToolCallID,
			ToolName: safeName(call.Name), Status: "pending", Detail: permissionDetail(rawCall)}
		choice, err := sink(ctx, event)
		if err != nil {
			return err
		}
		if choice == "allow_once" || choice == "reject_once" {
			decision = choice
		}
	}
	if decision == "" {
		return p.permissionReply(id, "cancelled", "")
	}
	return p.permissionReply(id, "selected", ids[decision])
}

func (p *acpProcess) permissionReply(id json.RawMessage, outcome, optionID string) error {
	value := map[string]any{"outcome": outcome}
	if outcome == "selected" {
		value["optionId"] = optionID
	}
	return p.writeJSON(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": map[string]any{"outcome": value}})
}

func (p *acpProcess) readLine(ctx context.Context) ([]byte, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		line, err := p.reader.ReadBytes('\n')
		if len(line) > acpMaxLine {
			return nil, ErrWorkerProtocol
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, ErrWorkerStream
			}
			return nil, ErrWorkerStream
		}
		line = []byte(strings.TrimSpace(string(line)))
		if len(line) != 0 {
			return line, nil
		}
	}
}

func rpcID(raw json.RawMessage, expected int64) bool {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n == expected
	}
	var s string
	return json.Unmarshal(raw, &s) == nil && s == strconv.FormatInt(expected, 10)
}

func acpError(message string) error {
	if len(message) > 16<<10 {
		message = message[:16<<10]
	}
	if err := terminalFailure(message, false); err != nil {
		return err
	}
	return ErrWorkerFailed
}

// ParseACPEvent removes provider-private fields before an event reaches the
// relay. Thinking text and tool arguments never cross this boundary.
func ParseACPEvent(line []byte) (Event, error) {
	var envelope struct {
		Method string `json:"method"`
		Params struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				SessionUpdate string          `json:"sessionUpdate"`
				ToolCallID    string          `json:"toolCallId"`
				Name          string          `json:"name"`
				Status        string          `json:"status"`
				Args          json.RawMessage `json:"args"`
				RawInput      json.RawMessage `json:"rawInput"`
				Content       json.RawMessage `json:"content"`
			} `json:"update"`
		} `json:"params"`
	}
	if !utf8.Valid(line) || json.Unmarshal(line, &envelope) != nil || envelope.Method != "session/update" {
		return Event{}, ErrWorkerProtocol
	}
	u := envelope.Params.Update
	ev := Event{Conversation: envelope.Params.SessionID, ToolCallID: u.ToolCallID, ToolName: safeName(u.Name), Status: u.Status}
	switch u.SessionUpdate {
	case "agent_message_chunk":
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &content) != nil || content.Type != "text" || !utf8.ValidString(content.Text) || len(content.Text) > acpMaxText {
			return Event{}, ErrWorkerProtocol
		}
		ev.Kind, ev.Text = "text", content.Text
	case "agent_thought_chunk":
		ev.Kind = "thinking"
	case "tool_call", "tool_call_update":
		if u.Name == "ask_question" {
			if u.Status != "pending" && u.Status != "in_progress" && u.Status != "completed" && u.Status != "failed" && u.Status != "cancelled" {
				return Event{}, ErrWorkerProtocol
			}
			ev.Kind = "question"
			if u.Status == "pending" || u.Status == "in_progress" {
				questions, err := decodeQuestions(u.Args, u.RawInput)
				if err != nil {
					return Event{}, err
				}
				ev.Questions = questions
			}
		} else {
			ev.Kind = "tool"
		}
	default:
		return Event{}, nil
	}
	return ev, nil
}

func decodeQuestions(args, raw json.RawMessage) ([]Question, error) {
	var body struct {
		Questions []Question `json:"questions"`
	}
	for _, data := range []json.RawMessage{args, raw} {
		if len(data) != 0 && json.Unmarshal(data, &body) == nil && body.Questions != nil {
			break
		}
	}
	if len(body.Questions) != 1 || len(body.Questions[0].Options) < 2 || len(body.Questions[0].Options) > acpMaxQuestions {
		return nil, ErrWorkerProtocol
	}
	q := body.Questions[0]
	if strings.TrimSpace(q.Question) == "" || len(q.Question) > acpMaxQuestion || !utf8.ValidString(q.Question) {
		return nil, ErrWorkerProtocol
	}
	seen := make(map[string]struct{}, len(q.Options))
	for _, option := range q.Options {
		if option == "" || option != strings.TrimSpace(option) || !utf8.ValidString(option) || len(option) > acpMaxQuestion || option == "User Skipped" {
			return nil, ErrWorkerProtocol
		}
		if _, ok := seen[option]; ok {
			return nil, ErrWorkerProtocol
		}
		seen[option] = struct{}{}
	}
	return body.Questions, nil
}

var (
	acpCredential     = regexp.MustCompile(`(?i)(password|passwd|token|secret|api[_-]?key|authorization)([[:space:]]*[:=][[:space:]]*|[[:space:]]+)[^[:space:]]+`)
	acpCredentialFlag = regexp.MustCompile(`(?i)(--?(?:password|passwd|token|secret|api[-_]?key|authorization))(?:=|[[:space:]]+)("[^"]*"|'[^']*'|[^[:space:]]+)`)
	acpBearer         = regexp.MustCompile(`(?i)\bBearer[[:space:]]+[A-Za-z0-9._~+/=-]+`)
	acpURLUser        = regexp.MustCompile(`(?i)(https?://)[^/@[:space:]]+@`)
)

func sanitizePermissionDetail(text string) string {
	text = acpCredential.ReplaceAllString(text, "$1=[redacted]")
	text = acpCredentialFlag.ReplaceAllString(text, "$1=[redacted]")
	text = acpBearer.ReplaceAllString(text, "Bearer [redacted]")
	return acpURLUser.ReplaceAllString(text, `${1}[redacted]@`)
}

func permissionDetail(raw json.RawMessage) string {
	var call struct {
		Name     string         `json:"name"`
		RawInput map[string]any `json:"rawInput"`
	}
	if json.Unmarshal(raw, &call) != nil || call.Name == "" || len(call.Name) > 80 {
		return "Antigravity requested an unsupported tool action."
	}
	if call.Name == "run_command" {
		if command, ok := call.RawInput["CommandLine"].(string); ok && command != "" {
			command = sanitizePermissionDetail(command)
			if len(command) > acpMaxToolDetail {
				command = command[:acpMaxToolDetail] + "…"
			}
			return "Run command once: " + command
		}
	}
	if summary, ok := call.RawInput["toolSummary"].(string); ok && summary != "" {
		summary = sanitizePermissionDetail(summary)
		if len(summary) > acpMaxToolDetail {
			summary = summary[:acpMaxToolDetail] + "…"
		}
		return call.Name + ": " + summary
	}
	return "Allow one use of tool: " + call.Name
}

func safeName(name string) string {
	if name == "" || len(name) > 80 || strings.ContainsAny(name, "\r\n") {
		return "tool"
	}
	return name
}
