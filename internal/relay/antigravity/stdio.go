// Package antigravity connects one local stream-json frontend to native
// workers. No HTTP listener or Google credentials are exposed to clients.
package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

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

// ServeSession is the crash-safe stream entry point. A frontend that supplies
// a stable session ID and request IDs gets durable duplicate-turn protection.
// The legacy Serve wrapper remains best-effort for older frontends.
func ServeSession(ctx context.Context, m Selector, workspace, model, conversation, frontendSession string, in io.Reader, out io.Writer) error {
	if frontendSession != "" && !worker.ValidID(frontendSession) {
		return errors.New("session must be a UUID")
	}
	turns := newWorkerTurns(ctx, m, workspace, model, conversation, frontendSession)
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
	scanner := bufio.NewScanner(in)
	scanner.Buffer(nil, 5<<20)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		var input struct {
			Event     string `json:"event"`
			RequestID string `json:"request_id"`
			Message   struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
		}
		if !utf8.Valid(scanner.Bytes()) || json.Unmarshal(scanner.Bytes(), &input) != nil || input.Event != "user" || input.Message.Role != "user" || strings.TrimSpace(input.Message.Content) == "" {
			return errors.New("expected a stream-json user event with text content")
		}
		var r worker.Result
		status := "SUCCESS"
		if line, ok := syntax.Match(input.Message.Content); ok {
			// Commands must be single plain user events. Keep unsupported
			// attachments local without running the action or opening a worker.
			decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&input) != nil {
				line = ""
			}
			r = worker.Result{Conversation: currentID, Response: syntax.ReplyMarker + " " + local.Run(ctx, line)}
		} else {
			var err error
			if turns.journal != nil && !worker.ValidID(input.RequestID) {
				return errors.New("a stable request_id is required for a session-backed Antigravity turn")
			}
			r, err = turns.run(ctx, input.Message.Content, input.RequestID)
			if err != nil {
				message := blockedTurn(err)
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
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanner.Err() != nil {
		return errors.New("cannot read Antigravity frontend input")
	}
	return nil
}
