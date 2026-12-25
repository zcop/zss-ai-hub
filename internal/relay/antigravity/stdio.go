// Package antigravity connects one local stream-json frontend to native
// workers. No HTTP listener or Google credentials are exposed to clients.
package antigravity

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity/worker"
	"zss.local/zai/internal/relay/commands"
	"zss.local/zai/internal/relay/commands/syntax"
)

type Selector interface {
	commands.Catalog
	SwitchReady(context.Context, string) (manager.Profile, error)
	Root() string
	PrepareWorkerTurn(context.Context, string) (string, error)
	WorkerHistoryHome(context.Context) (string, error)
	WorkerTargetForFamily(context.Context, string) (manager.WorkerTarget, error)
	ReportWorkerQuota(context.Context, manager.WorkerTarget) error
	ReportWorkerOutcome(context.Context, manager.WorkerTarget, string, int) error
	ScheduleWorkerRecheck(context.Context, manager.WorkerTarget) error
}

func Serve(ctx context.Context, m Selector, workspace, model, conversation string, in io.Reader, out io.Writer) error {
	return ServeSession(ctx, m, workspace, model, conversation, "", in, out)
}

// ServeSessionStream enables the normalized live event contract. ServeSession
// retains the historical one-result stream-json behavior for existing clients.
func ServeSessionStream(ctx context.Context, m Selector, workspace, model, conversation, frontendSession string, in io.Reader, out io.Writer) error {
	return serveSession(ctx, m, workspace, model, conversation, frontendSession, in, out, true)
}

// ServeSession is the crash-safe stream entry point. A frontend that supplies
// a stable session ID and request IDs gets durable duplicate-turn protection.
// The legacy Serve wrapper remains best-effort for older frontends.
func ServeSession(ctx context.Context, m Selector, workspace, model, conversation, frontendSession string, in io.Reader, out io.Writer) error {
	return serveSession(ctx, m, workspace, model, conversation, frontendSession, in, out, false)
}

func serveSession(ctx context.Context, m Selector, workspace, model, conversation, frontendSession string, in io.Reader, out io.Writer, stream bool) error {
	if frontendSession != "" && !worker.ValidID(frontendSession) {
		return errors.New("session must be a UUID")
	}
	turns := newWorkerTurns(ctx, m, workspace, model, conversation, frontendSession, stream)
	defer turns.session.Close()
	local := commands.Handler{
		Catalog: m, Provider: "antigravity", AuthMode: "google_oauth", Label: "Antigravity",
		Switch:      m.SwitchReady,
		Acknowledge: turns.acknowledge,
	}
	currentID := conversation
	// Unblock a frontend waiting for its next line on interrupt.
	if input, ok := in.(io.ReadCloser); ok {
		stop := context.AfterFunc(ctx, func() { _ = input.Close() })
		defer stop()
	}
	inputs, inputErr := relayInputs(ctx, in)
	enc := json.NewEncoder(out)
	next := func() (relayInput, error) { return readRelayInput(ctx, inputs, inputErr) }
	for {
		item, err := next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if item.Event != "user" {
			return errors.New("expected a stream-json user event with text content")
		}
		var r worker.Result
		status := "SUCCESS"
		if line, ok := syntax.Match(item.Content); ok {
			// Commands must be single plain user events. Keep unsupported
			// attachments local without running the action or opening a worker.
			if item.Extra {
				line = ""
			}
			r = worker.Result{Conversation: currentID, Response: syntax.ReplyMarker + " " + local.Run(ctx, line)}
		} else {
			var err error
			if turns.journal != nil && !worker.ValidID(item.RequestID) {
				return errors.New("a stable request_id is required for a session-backed Antigravity turn")
			}
			var sink worker.EventSink
			if stream {
				sink = func(wait context.Context, event worker.Event) (string, error) {
					decisionID, err := writeWorkerEvent(enc, out, event)
					if err != nil {
						return "", err
					}
					if event.Kind != "question" && event.Kind != "permission" {
						return "", nil
					}
					for {
						answer, err := readRelayInput(wait, inputs, inputErr)
						if err != nil {
							return "", err
						}
						if answer.Event == "cancel" {
							return "", worker.ErrDecisionCancelled
						}
						if answer.Event == "answer" {
							if event.Kind == "permission" && answer.ToolCallID == "" {
								if err := writeRelayNotice(enc, out, event.Conversation, "Permission decisions require the matching decision_id."); err != nil {
									return "", err
								}
								continue
							}
							if answer.ToolCallID != "" && answer.ToolCallID != decisionID {
								if err := writeRelayNotice(enc, out, event.Conversation, "That answer belongs to a different pending decision."); err != nil {
									return "", err
								}
								continue
							}
							return answer.Content, nil
						}
						// Native AGY sends a normal user event for a picker answer.
						// Preserve that compatibility while keeping local commands out
						// of the decision channel.
						if answer.Event == "user" && event.Kind == "question" && strings.TrimSpace(answer.Content) != "" {
							if line, localInput := syntax.Match(answer.Content); localInput && line != "" {
								if err := writeRelayNotice(enc, out, event.Conversation, "A decision is pending. Answer the question before sending a ZAI command."); err != nil {
									return "", err
								}
								continue
							}
							return answer.Content, nil
						}
						if err := writeRelayNotice(enc, out, event.Conversation, "A decision is pending. Answer it or send a cancel event."); err != nil {
							return "", err
						}
					}
				}
			}
			r, err = turns.runStream(ctx, item.Content, item.RequestID, sink)
			if err != nil {
				// Preserve the historical relay exit behavior for the legacy
				// final-result transport. The live ACP transport can safely
				// report a sanitized startup failure as an event result.
				if !stream && errors.Is(err, worker.ErrWorkerStart) {
					return err
				}
				message := blockedTurn(err)
				// The live ACP transport must keep its event stream usable after
				// a native turn fails. A raw worker failure would otherwise close
				// the bridge before the frontend receives a result and would look
				// like a network disconnect. Legacy result-only clients retain
				// their existing error return behavior.
				if message == "" && stream && errors.Is(err, worker.ErrWorkerFailed) {
					message = err.Error()
				}
				if message == "" {
					return err
				}
				status = "ERROR"
				r = worker.Result{Conversation: currentID, Response: syntax.ReplyMarker + " " + message}
			}
			if r.Conversation != "" {
				currentID = r.Conversation
			}
		}
		if err := enc.Encode(map[string]any{"event": "result", "result": map[string]string{"status": status, "conversation_id": r.Conversation, "response": r.Response}}); err != nil {
			return err
		}
		if status == "SUCCESS" && turns.journalStarted {
			if err := turns.acknowledgeTurn(ctx); err != nil {
				return err
			}
		}
	}
}

type relayInput struct {
	Event      string
	RequestID  string
	ToolCallID string
	Content    string
	Extra      bool
}

func relayInputs(ctx context.Context, in io.Reader) (<-chan relayInput, <-chan error) {
	items := make(chan relayInput)
	errs := make(chan error, 1)
	go func() {
		defer close(items)
		defer close(errs)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(nil, 5<<20)
		for scanner.Scan() {
			item, err := parseRelayInput(scanner.Bytes())
			if err != nil {
				errs <- err
				return
			}
			select {
			case items <- item:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			errs <- errors.New("cannot read Antigravity frontend input")
		}
	}()
	return items, errs
}

func parseRelayInput(raw []byte) (relayInput, error) {
	if !utf8.Valid(raw) {
		return relayInput{}, errors.New("expected valid UTF-8 stream-json input")
	}
	var input struct {
		Event      string `json:"event"`
		RequestID  string `json:"request_id"`
		ToolCallID string `json:"tool_call_id"`
		DecisionID string `json:"decision_id"`
		Answer     string `json:"answer"`
		Message    struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return relayInput{}, errors.New("expected a stream-json user event with text content")
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	allowed := map[string]bool{"event": true, "request_id": true, "message": true, "tool_call_id": true, "decision_id": true, "answer": true}
	extra := false
	for key := range fields {
		if !allowed[key] {
			extra = true
		}
	}
	if rawMessage, ok := fields["message"]; ok {
		var messageFields map[string]json.RawMessage
		if json.Unmarshal(rawMessage, &messageFields) == nil {
			for key := range messageFields {
				if key != "role" && key != "content" {
					extra = true
				}
			}
		}
	}
	if input.ToolCallID == "" {
		input.ToolCallID = input.DecisionID
	}
	switch input.Event {
	case "user":
		if input.Message.Role != "user" || strings.TrimSpace(input.Message.Content) == "" {
			return relayInput{}, errors.New("expected a stream-json user event with text content")
		}
		return relayInput{Event: input.Event, RequestID: input.RequestID, Content: input.Message.Content, Extra: extra}, nil
	case "answer":
		if strings.TrimSpace(input.Answer) == "" {
			input.Answer = input.Message.Content
		}
		if strings.TrimSpace(input.Answer) == "" {
			return relayInput{}, errors.New("expected a decision answer")
		}
		return relayInput{Event: input.Event, ToolCallID: input.ToolCallID, Content: input.Answer}, nil
	case "cancel":
		return relayInput{Event: input.Event, ToolCallID: input.ToolCallID}, nil
	default:
		return relayInput{}, errors.New("expected a stream-json user, answer, or cancel event")
	}
}

func readRelayInput(ctx context.Context, items <-chan relayInput, errs <-chan error) (relayInput, error) {
	for items != nil || errs != nil {
		select {
		case <-ctx.Done():
			return relayInput{}, ctx.Err()
		case item, ok := <-items:
			if !ok {
				items = nil
				continue
			}
			return item, nil
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			if err == nil {
				continue
			}
			return relayInput{}, err
		}
	}
	return relayInput{}, io.EOF
}

func writeWorkerEvent(enc *json.Encoder, out io.Writer, event worker.Event) (string, error) {
	var payload map[string]any
	decisionID := ""
	switch event.Kind {
	case "text":
		payload = map[string]any{"event": "text", "conversation_id": event.Conversation, "text": event.Text}
	case "thinking":
		payload = map[string]any{"event": "thinking", "conversation_id": event.Conversation}
	case "tool":
		payload = map[string]any{"event": "tool", "conversation_id": event.Conversation, "tool_call_id": event.ToolCallID, "tool_name": event.ToolName, "status": event.Status}
	case "question":
		decisionID = uuid.NewString()
		payload = map[string]any{"event": "question", "conversation_id": event.Conversation, "tool_call_id": event.ToolCallID, "decision_id": decisionID, "questions": event.Questions}
	case "permission":
		decisionID = uuid.NewString()
		payload = map[string]any{"event": "permission", "conversation_id": event.Conversation, "tool_call_id": event.ToolCallID, "decision_id": decisionID, "tool_name": event.ToolName, "detail": event.Detail}
	default:
		return "", nil
	}
	if err := enc.Encode(payload); err != nil {
		return "", err
	}
	if f, ok := out.(interface{ Flush() error }); ok {
		return decisionID, f.Flush()
	}
	return decisionID, nil
}

func writeRelayNotice(enc *json.Encoder, out io.Writer, conversation, message string) error {
	return enc.Encode(map[string]any{"event": "notice", "conversation_id": conversation, "message": message})
}
