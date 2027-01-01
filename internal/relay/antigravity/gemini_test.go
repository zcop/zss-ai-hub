package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zss.local/zai/internal/providers/antigravity/worker"
)

func TestGeminiStreamPermissionUsesAskQuestionSchema(t *testing.T) {
	rec := httptest.NewRecorder()
	stream := NewGeminiStream(rec)
	err := stream.Event(worker.Event{
		Kind:       "permission",
		ToolCallID: "11111111-1111-4111-8111-111111111111",
		ToolName:   "run_command",
		Detail:     "Run command once: git status",
	}, false)
	if err != nil {
		t.Fatalf("Event failed: %v", err)
	}
	raw := strings.TrimPrefix(strings.TrimSpace(rec.Body.String()), "data: ")
	var payload struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					FunctionCall struct {
						Name string         `json:"name"`
						Args map[string]any `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	call := payload.Candidates[0].Content.Parts[0].FunctionCall
	if call.Name != "ask_question" {
		t.Fatalf("unexpected function name: %q", call.Name)
	}
	if _, hasDetail := call.Args["detail"]; hasDetail {
		t.Fatalf("unexpected detail key in args: %v", call.Args)
	}
	if _, hasTool := call.Args["tool"]; hasTool {
		t.Fatalf("unexpected tool key in args: %v", call.Args)
	}
	questions, ok := call.Args["questions"].([]any)
	if !ok || len(questions) != 1 {
		t.Fatalf("expected 1 question in args, got %v", call.Args)
	}
	q := questions[0].(map[string]any)
	if q["question"] != "Run command once: git status" {
		t.Fatalf("unexpected question text: %v", q["question"])
	}
	options := q["options"].([]any)
	if len(options) != 2 || options[0] != "Allow once" || options[1] != "Deny" {
		t.Fatalf("unexpected options: %v", options)
	}
}

func TestParseGeminiRequestFunctionErrorCancelsDecision(t *testing.T) {
	body := map[string]any{
		"systemInstruction": map[string]any{
			"parts": []any{map[string]any{"text": "Conversation ID: 22222222-2222-4222-8222-222222222222"}},
		},
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "<USER_REQUEST>\nhi\n</USER_REQUEST>"}}},
			map[string]any{"role": "model", "parts": []any{map[string]any{
				"functionCall":     map[string]any{"name": "ask_question", "id": "33333333-3333-4333-8333-333333333333", "args": map[string]any{}},
				"thoughtSignature": "sig-1",
			}}},
			map[string]any{"role": "user", "parts": []any{map[string]any{
				"functionResponse": map[string]any{
					"name":     "ask_question",
					"id":       "33333333-3333-4333-8333-333333333333",
					"response": map[string]any{"error": "invalid arguments"},
				},
			}}},
		},
	}
	data, _ := json.Marshal(body)
	req, err := ParseGeminiRequest("/v1beta/models/gemini-helium-high:streamGenerateContent", data)
	if err != nil {
		t.Fatalf("ParseGeminiRequest failed: %v", err)
	}
	if !req.CancelDecision {
		t.Fatalf("expected CancelDecision=true, got %+v", req)
	}
	if req.Prompt != "" {
		t.Fatalf("expected empty prompt, got %q", req.Prompt)
	}
	if req.AnswerID != "33333333-3333-4333-8333-333333333333" || req.AnswerSignature != "sig-1" {
		t.Fatalf("unexpected correlation metadata: id=%q sig=%q", req.AnswerID, req.AnswerSignature)
	}
}

func TestNormalizePermissionAnswer(t *testing.T) {
	cases := map[string]string{
		"Allow once":   "allow_once",
		"allow_once":   "allow_once",
		"1":            "allow_once",
		"Deny":         "reject_once",
		"reject_once":  "reject_once",
		"2":            "reject_once",
		"User Skipped": "reject_once",
		"something":    "reject_once",
	}
	for in, want := range cases {
		if got := normalizePermissionAnswer(in); got != want {
			t.Fatalf("normalizePermissionAnswer(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakePermissionBackend struct {
	gotAnswer chan string
}

func (f *fakePermissionBackend) RunGeminiTurn(ctx context.Context, req GeminiRequest, sink worker.EventSink) (worker.Result, error) {
	ans, err := sink(ctx, worker.Event{
		Kind:       "permission",
		ToolCallID: "44444444-4444-4444-8444-444444444444",
		ToolName:   "run_command",
		Detail:     "Run command once: dir",
	})
	if err != nil {
		return worker.Result{}, err
	}
	f.gotAnswer <- ans
	return worker.Result{Conversation: req.Conversation, Response: "done:" + ans}, nil
}

func TestGeminiGatewayPermissionErrorDeniesInsteadOf409(t *testing.T) {
	backend := &fakePermissionBackend{gotAnswer: make(chan string, 1)}
	gw := NewGeminiGateway(backend, "secret")
	conv := "55555555-5555-4555-8555-555555555555"

	startBody, _ := json.Marshal(map[string]any{
		"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": "Conversation ID: " + conv}}},
		"contents":          []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "<USER_REQUEST>\ngo\n</USER_REQUEST>"}}}},
	})
	req1 := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-helium-high:streamGenerateContent", bytes.NewReader(startBody))
	req1.Header.Set("x-goog-api-key", "secret")
	rec1 := httptest.NewRecorder()
	gw.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("start status = %d, body = %s", rec1.Code, rec1.Body.String())
	}
	var startResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					FunctionCall struct {
						ID string `json:"id"`
					} `json:"functionCall"`
					ThoughtSignature string `json:"thoughtSignature"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	rawStart := strings.TrimPrefix(strings.TrimSpace(rec1.Body.String()), "data: ")
	if err := json.Unmarshal([]byte(rawStart), &startResp); err != nil {
		t.Fatalf("invalid start SSE JSON %q: %v", rawStart, err)
	}
	callID := startResp.Candidates[0].Content.Parts[0].FunctionCall.ID
	sig := startResp.Candidates[0].Content.Parts[0].ThoughtSignature

	errBody, _ := json.Marshal(map[string]any{
		"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": "Conversation ID: " + conv}}},
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "<USER_REQUEST>\ngo\n</USER_REQUEST>"}}},
			map[string]any{"role": "model", "parts": []any{map[string]any{
				"functionCall":     map[string]any{"name": "ask_question", "id": callID, "args": map[string]any{}},
				"thoughtSignature": sig,
			}}},
			map[string]any{"role": "user", "parts": []any{map[string]any{
				"functionResponse": map[string]any{
					"name":     "ask_question",
					"id":       callID,
					"response": map[string]any{"error": "invalid arguments"},
				},
			}}},
		},
	})
	req2 := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-helium-high:streamGenerateContent", bytes.NewReader(errBody))
	req2.Header.Set("x-goog-api-key", "secret")
	rec2 := httptest.NewRecorder()
	gw.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("error callback status = %d (want 200), body = %s", rec2.Code, rec2.Body.String())
	}
	if ans := <-backend.gotAnswer; ans != "reject_once" {
		t.Fatalf("backend received %q, want reject_once", ans)
	}
	if !strings.Contains(rec2.Body.String(), "done:reject_once") {
		t.Fatalf("unexpected stream body: %s", rec2.Body.String())
	}
}
