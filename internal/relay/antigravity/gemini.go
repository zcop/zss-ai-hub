package antigravity

// This file contains the wire-level pieces used by a native AGY frontend.
// AGY's gateway mode speaks Gemini HTTP and server-sent events. The manager
// and worker layers use their own normalized events, so this adapter deliberately
// keeps no account, credential, or profile state.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"zss.local/zai/internal/providers/antigravity/worker"
)

const (
	GeminiMaxRequestBytes = 32 << 20
	geminiUserStart       = "<USER_REQUEST>\n"
	geminiUserEnd         = "\n</USER_REQUEST>"
)

var geminiModelPath = regexp.MustCompile(`^/v1beta/models/([A-Za-z0-9][A-Za-z0-9._+\-]{0,127}):streamGenerateContent$`)

// GeminiRequest is the small, provider-neutral view needed to admit one AGY
// turn. History, tool schemas, and system instructions remain in Raw.
type GeminiRequest struct {
	Conversation    string
	Model           string
	Prompt          string
	Answer          string
	AnswerID        string
	AnswerSignature string
	CancelDecision  bool
	Raw             map[string]any
}

// ParseGeminiRequest validates the endpoint and extracts exactly one current
// user turn. It accepts both normal AGY envelopes and a functionResponse used
// to answer a relay-generated picker.
func ParseGeminiRequest(path string, body []byte) (GeminiRequest, error) {
	if len(body) == 0 || len(body) > GeminiMaxRequestBytes {
		return GeminiRequest{}, errors.New("invalid or oversized AGY request")
	}
	modelMatch := geminiModelPath.FindStringSubmatch(strings.TrimSuffix(strings.SplitN(path, "?", 2)[0], "/"))
	if modelMatch == nil {
		return GeminiRequest{}, errors.New("unsupported AGY generation endpoint")
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil || raw == nil {
		return GeminiRequest{}, errors.New("invalid AGY JSON request")
	}
	conversation, err := conversationID(raw)
	if err != nil {
		return GeminiRequest{}, err
	}
	contents, ok := raw["contents"].([]any)
	if !ok || len(contents) == 0 {
		return GeminiRequest{}, errors.New("AGY request has no conversation contents")
	}
	end := len(contents)
	for end > 0 && geminiSystemNotice(contents[end-1]) {
		end--
	}
	if end == 0 {
		return GeminiRequest{}, errors.New("AGY request has no current user turn")
	}
	last, ok := contents[end-1].(map[string]any)
	if !ok || last["role"] != "user" {
		return GeminiRequest{}, errors.New("AGY request has no current user turn")
	}
	for i := end - 1; i >= 0; i-- {
		item, ok := contents[i].(map[string]any)
		if !ok {
			return GeminiRequest{}, errors.New("invalid AGY conversation content")
		}
		role, _ := item["role"].(string)
		if role != "user" {
			continue
		}
		parts, ok := item["parts"].([]any)
		if !ok || len(parts) == 0 {
			return GeminiRequest{}, errors.New("invalid AGY user content")
		}
		if answer, answerID, found := functionAnswer(parts); found {
			return GeminiRequest{Conversation: conversation, Model: modelMatch[1], Answer: answer, AnswerID: answerID,
				AnswerSignature: geminiFunctionSignature(contents, i, answerID), Raw: raw}, nil
		}
		if i == end-1 {
			if answerID, found := functionAnswerError(parts); found {
				return GeminiRequest{Conversation: conversation, Model: modelMatch[1], AnswerID: answerID,
					AnswerSignature: geminiFunctionSignature(contents, i, answerID), CancelDecision: true, Raw: raw}, nil
			}
		}
		if len(parts) != 1 {
			return GeminiRequest{}, errors.New("AGY multipart content is not supported by the local relay")
		}
		text, found := textPart(parts)
		if !found {
			continue
		}
		prompt, valid := unwrapUserRequest(text)
		if !valid {
			return GeminiRequest{}, errors.New("AGY request has an invalid user envelope")
		}
		if strings.TrimSpace(prompt) == "" {
			return GeminiRequest{}, errors.New("AGY request has an empty user prompt")
		}
		return GeminiRequest{Conversation: conversation, Model: modelMatch[1], Prompt: prompt, Raw: raw}, nil
	}
	return GeminiRequest{}, errors.New("AGY request has no user prompt")
}

func conversationID(raw map[string]any) (string, error) {
	instructions, ok := raw["systemInstruction"].(map[string]any)
	if !ok {
		return "", errors.New("AGY request has no conversation ID")
	}
	parts, ok := instructions["parts"].([]any)
	if !ok {
		return "", errors.New("AGY request has invalid system instruction")
	}
	var found string
	for _, value := range parts {
		part, ok := value.(map[string]any)
		if !ok {
			continue
		}
		text, _ := part["text"].(string)
		for _, line := range strings.Split(text, "\n") {
			id, ok := strings.CutPrefix(line, "Conversation ID: ")
			if !ok {
				continue
			}
			parsed, err := uuid.Parse(strings.TrimSpace(id))
			if err != nil || parsed == uuid.Nil || found != "" {
				return "", errors.New("AGY request has an invalid conversation ID")
			}
			found = parsed.String()
		}
	}
	if found == "" {
		return "", errors.New("AGY request has no conversation ID")
	}
	return found, nil
}

func textPart(parts []any) (string, bool) {
	if len(parts) == 0 {
		return "", false
	}
	part, ok := parts[0].(map[string]any)
	if !ok || len(part) != 1 {
		return "", false
	}
	text, ok := part["text"].(string)
	return text, ok
}

func functionAnswer(parts []any) (string, string, bool) {
	if len(parts) != 1 {
		return "", "", false
	}
	part, ok := parts[0].(map[string]any)
	if !ok {
		return "", "", false
	}
	response, ok := part["functionResponse"].(map[string]any)
	if !ok || response["name"] != "ask_question" {
		return "", "", false
	}
	body, ok := response["response"].(map[string]any)
	if !ok {
		return "", "", false
	}
	answer, ok := body["output"].(string)
	if !ok || strings.TrimSpace(answer) == "" {
		return "", "", false
	}
	answerID, _ := response["id"].(string)
	return answer, answerID, true
}

// functionAnswerError detects an ask_question functionResponse on the current
// turn that carries an error or omits output, so the gateway cancels or denies
// the pending decision instead of re-reading an earlier user prompt.
func functionAnswerError(parts []any) (string, bool) {
	if len(parts) != 1 {
		return "", false
	}
	part, ok := parts[0].(map[string]any)
	if !ok {
		return "", false
	}
	response, ok := part["functionResponse"].(map[string]any)
	if !ok || response["name"] != "ask_question" {
		return "", false
	}
	body, ok := response["response"].(map[string]any)
	if !ok {
		return "", false
	}
	if output, ok := body["output"].(string); ok && strings.TrimSpace(output) != "" {
		return "", false
	}
	answerID, _ := response["id"].(string)
	return answerID, true
}

func geminiFunctionSignature(contents []any, answerIndex int, answerID string) string {
	if answerIndex <= 0 {
		return ""
	}
	item, ok := contents[answerIndex-1].(map[string]any)
	if !ok || item["role"] != "model" {
		return ""
	}
	parts, ok := item["parts"].([]any)
	if !ok || len(parts) == 0 {
		return ""
	}
	var fallback string
	for _, raw := range parts {
		part, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		signature, _ := part["thoughtSignature"].(string)
		if signature == "" {
			continue
		}
		if fallback == "" {
			fallback = signature
		}
		call, _ := part["functionCall"].(map[string]any)
		callID, _ := call["id"].(string)
		if answerID != "" && callID == answerID {
			return signature
		}
	}
	return fallback
}

func geminiSystemNotice(value any) bool {
	item, ok := value.(map[string]any)
	if !ok || item["role"] != "user" {
		return false
	}
	parts, ok := item["parts"].([]any)
	if !ok || len(parts) != 1 {
		return false
	}
	part, ok := parts[0].(map[string]any)
	if !ok || len(part) != 1 {
		return false
	}
	text, ok := part["text"].(string)
	return ok && strings.HasPrefix(text, "The following is a <SYSTEM_MESSAGE>") && strings.HasSuffix(text, "</SYSTEM_MESSAGE>") && !strings.Contains(text, "<USER_REQUEST>")
}

func unwrapUserRequest(text string) (string, bool) {
	if !strings.HasPrefix(text, geminiUserStart) {
		return "", false
	}
	rest := strings.TrimPrefix(text, geminiUserStart)
	if strings.Count(rest, geminiUserEnd) != 1 {
		return "", false
	}
	end := strings.Index(rest, geminiUserEnd)
	if end < 0 {
		return "", false
	}
	suffix := rest[end+len(geminiUserEnd):]
	if strings.Contains(suffix, "<USER_REQUEST>") {
		return "", false
	}
	return rest[:end], true
}

// GeminiStream starts an SSE response and returns a writer for normalized
// worker events. It never writes credentials or provider-private fields.
type GeminiStream struct {
	w       http.ResponseWriter
	flush   http.Flusher
	started bool
	closed  bool
}

func NewGeminiStream(w http.ResponseWriter) *GeminiStream {
	flush, _ := w.(http.Flusher)
	return &GeminiStream{w: w, flush: flush}
}

func (s *GeminiStream) begin() {
	if s.started {
		return
	}
	s.w.Header().Set("Content-Type", "text/event-stream")
	s.w.Header().Set("Cache-Control", "no-cache")
	s.w.Header().Set("Connection", "keep-alive")
	s.w.WriteHeader(http.StatusOK)
	s.started = true
}

// Event writes one normalized worker event in the shape consumed by native
// AGY. A result event is represented by a final candidate with STOP.
func (s *GeminiStream) Event(event worker.Event, final bool) error {
	if s.closed {
		return errors.New("AGY stream is closed")
	}
	var parts []map[string]any
	switch event.Kind {
	case "text":
		parts = []map[string]any{{"text": event.Text}}
	case "thinking":
		parts = []map[string]any{{"text": event.Text, "thought": true}}
	case "question", "permission":
		callID, err := uuid.Parse(event.ToolCallID)
		if err != nil || callID == uuid.Nil {
			callID = uuid.New()
		}
		args := map[string]any{"questions": event.Questions}
		if event.Kind == "permission" {
			prompt := strings.TrimSpace(event.Detail)
			if prompt == "" {
				name := strings.TrimSpace(event.ToolName)
				if name == "" {
					name = "this tool"
				}
				prompt = "Allow one use of tool: " + name
			}
			args = map[string]any{
				"questions": []worker.Question{{
					Question: prompt,
					Options:  []string{"Allow once", "Deny"},
				}},
			}
		}
		parts = []map[string]any{{"functionCall": map[string]any{"name": "ask_question", "id": callID.String(), "args": args},
			"thoughtSignature": base64.StdEncoding.EncodeToString(callID[:])}}
		final = true
	case "result":
		parts = []map[string]any{{"text": event.Text}}
		final = true
	default:
		return nil
	}
	candidate := map[string]any{"index": 0, "content": map[string]any{"role": "model", "parts": parts}}
	if final {
		candidate["finishReason"] = "STOP"
	}
	return s.write(map[string]any{"candidates": []any{candidate}})
}

func (s *GeminiStream) Error(message string) error {
	if len(message) > 4096 {
		message = message[:4096]
	}
	return s.write(map[string]any{"error": map[string]any{"code": 500, "status": "INTERNAL", "message": message}})
}

// KeepAlive prevents native AGY's HTTP client from treating a tool call or
// model thinking period as a dead upstream stream.
func (s *GeminiStream) KeepAlive() error {
	if s.closed {
		return errors.New("AGY stream is closed")
	}
	s.begin()
	if _, err := io.WriteString(s.w, ": keepalive\n\n"); err != nil {
		return err
	}
	if s.flush != nil {
		s.flush.Flush()
	}
	return nil
}

func (s *GeminiStream) write(value any) error {
	s.begin()
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(s.w, "data: %s\n\n", data); err != nil {
		return err
	}
	if s.flush != nil {
		s.flush.Flush()
	}
	return nil
}

func (s *GeminiStream) Close() { s.closed = true }
