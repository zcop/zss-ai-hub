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
	"path/filepath"
	"strings"
	"time"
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
	WorkerTarget(context.Context) (manager.WorkerTarget, error)
}

func Serve(ctx context.Context, m Selector, workspace, model, conversation string, in io.Reader, out io.Writer) error {
	s := worker.Session{Root: m.Root(), Select: func(ctx context.Context) (worker.Config, error) {
		target, err := m.WorkerTarget(ctx)
		// A scheduled check may be rotating this login. Wait before
		// starting the turn. Never retry a prompt sent to a worker.
		for errors.Is(err, manager.ErrProfileBusy) {
			select {
			case <-ctx.Done():
				return worker.Config{}, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			target, err = m.WorkerTarget(ctx)
		}
		if err != nil {
			return worker.Config{}, err
		}
		home := filepath.Join(target.Home, ".gemini")
		mapping, err := worker.ResolveHistory(home)
		if err != nil {
			return worker.Config{}, err
		}
		return worker.Config{
			CredentialVersion: target.CredentialVersion, Profile: target.ID, Activation: target.Activation, Home: home, History: mapping,
			Workspace: workspace, Model: model, Conversation: conversation,
		}, nil
	}}
	defer s.Close()
	local := commands.Handler{
		Catalog: m, Provider: "antigravity", AuthMode: "google_oauth", Label: "Antigravity",
		Switch: m.SwitchReady,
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
			Event   string `json:"event"`
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
		}
		if !utf8.Valid(scanner.Bytes()) || json.Unmarshal(scanner.Bytes(), &input) != nil || input.Event != "user" || input.Message.Role != "user" || strings.TrimSpace(input.Message.Content) == "" {
			return errors.New("expected a stream-json user event with text content")
		}
		var r worker.Result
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
			result, err := s.Turn(ctx, input.Message.Content)
			if err != nil {
				return err
			}
			r = result
			currentID = r.Conversation
		}
		if err := enc.Encode(map[string]any{"event": "result", "result": map[string]string{"status": "SUCCESS", "conversation_id": r.Conversation, "response": r.Response}}); err != nil {
			return err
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
