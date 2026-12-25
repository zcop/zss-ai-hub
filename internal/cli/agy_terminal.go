package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/antigravity/worker"
	agyrelay "zss.local/zai/internal/relay/antigravity"
	"zss.local/zai/internal/ui/tui"
)

// agyTerminalLaunch adapts the structured AGY relay to a line-oriented
// terminal. It is intentionally separate from the shell wrapper. A wrapper
// may call this entry point only after the terminal bridge is available.
func agyTerminalLaunch(ctx context.Context, args []string, terminal manager.Terminal) error {
	if terminal.In == nil || terminal.Out == nil {
		return errors.New("Antigravity terminal bridge needs an interactive terminal")
	}
	options, err := parseAGYTerminalOptions(args)
	if err != nil {
		return err
	}
	model, conversation, workspace := options.model, options.conversation, options.workspace
	root, err := managerRoot()
	if err != nil {
		return err
	}
	m, err := manager.New(root, antigravity.Adapter{})
	if err != nil {
		return err
	}
	defer m.Close()

	inputReader, inputWriter := io.Pipe()
	outputReader, outputWriter := io.Pipe()
	defer inputReader.Close()
	defer outputReader.Close()

	bridgeCtx, cancel := context.WithCancel(ctx)
	relayDone := make(chan error, 1)
	frontendSession := uuid.NewString()
	go func() {
		relayDone <- agyrelay.ServeSessionStream(bridgeCtx, m, workspace, model, conversation, frontendSession, inputReader, outputWriter)
		_ = outputWriter.Close()
	}()
	defer func() {
		cancel()
		_ = inputWriter.Close()
		_ = outputReader.Close()
		<-relayDone
	}()

	// Closing stdin is the only portable way to unblock a line read when the
	// caller cancels a process attached to a real terminal.
	if closeable, ok := terminal.In.(io.Closer); ok {
		stop := context.AfterFunc(bridgeCtx, func() { _ = closeable.Close() })
		defer stop()
	}

	lines := bufio.NewReader(terminal.In)
	readLine := func(wait context.Context) (string, error) {
		line, err := lines.ReadString('\n')
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if err != nil && len(line) == 0 {
			if wait.Err() != nil {
				return "", wait.Err()
			}
			return "", err
		}
		return line, nil
	}

	sink := tui.AGYTerminalSink(readLine, terminal.Out)
	enc := json.NewEncoder(inputWriter)
	dec := json.NewDecoder(outputReader)
	for {
		prompt := options.prompt
		if prompt == "" {
			if _, err := fmt.Fprint(terminal.Out, "> "); err != nil {
				return err
			}
			prompt, err = readLine(ctx)
			if errors.Is(err, io.EOF) {
				_ = inputWriter.Close()
				return nil
			}
			if err != nil {
				_ = inputWriter.Close()
				return err
			}
			if strings.TrimSpace(prompt) == "" {
				continue
			}
		}
		if err := enc.Encode(map[string]any{
			"event":      "user",
			"request_id": uuid.NewString(),
			"message":    map[string]string{"role": "user", "content": prompt},
		}); err != nil {
			_ = inputWriter.Close()
			return err
		}

		for {
			var event agyTerminalEvent
			if err := dec.Decode(&event); err != nil {
				return err
			}
			switch event.Event {
			case "text", "thinking", "tool":
				if _, err := sink(ctx, event.workerEvent()); err != nil {
					_ = inputWriter.Close()
					return err
				}
			case "question", "permission":
				decisionID := event.DecisionID
				if decisionID == "" {
					return errors.New("Antigravity relay returned a decision without an ID")
				}
				live := event.workerEvent()
				// AGYTerminalSink returns the answer while the relay requires
				// the relay-generated decision ID for correlation.
				live.ToolCallID = decisionID
				answer, err := sink(ctx, live)
				if err != nil {
					_ = inputWriter.Close()
					return err
				}
				if err := enc.Encode(map[string]any{"event": "answer", "tool_call_id": decisionID, "answer": answer}); err != nil {
					_ = inputWriter.Close()
					return err
				}
			case "notice":
				if event.Message != "" {
					if _, err := fmt.Fprintln(terminal.Out, event.Message); err != nil {
						return err
					}
				}
			case "result":
				result := event.workerEvent()
				if _, err := sink(ctx, result); err != nil {
					_ = inputWriter.Close()
					return err
				}
				break
			default:
				return fmt.Errorf("unknown Antigravity relay event %q", event.Event)
			}
			if event.Event == "result" {
				break
			}
		}
		if options.oneShot {
			return nil
		}
		options.prompt = ""
	}
}

type agyTerminalEvent struct {
	Event        string            `json:"event"`
	Conversation string            `json:"conversation_id"`
	Text         string            `json:"text"`
	Status       string            `json:"status"`
	ToolCallID   string            `json:"tool_call_id"`
	DecisionID   string            `json:"decision_id"`
	ToolName     string            `json:"tool_name"`
	Detail       string            `json:"detail"`
	Questions    []worker.Question `json:"questions"`
	Message      string            `json:"message"`
	Result       struct {
		Status       string `json:"status"`
		Conversation string `json:"conversation_id"`
		Response     string `json:"response"`
	} `json:"result"`
}

func (e agyTerminalEvent) workerEvent() worker.Event {
	if e.Event == "result" {
		return worker.Event{Kind: "result", Conversation: e.Result.Conversation, Status: e.Result.Status, Text: e.Result.Response}
	}
	return worker.Event{
		Kind: e.Event, Conversation: e.Conversation, Text: e.Text, Status: e.Status,
		ToolCallID: e.ToolCallID, ToolName: e.ToolName, Detail: e.Detail, Questions: e.Questions,
	}
}

type agyTerminalOptions struct {
	model, conversation, workspace string
	prompt                         string
	oneShot                        bool
}

func parseAGYTerminalOptions(args []string) (agyTerminalOptions, error) {
	workspace, err := os.Getwd()
	if err != nil {
		return agyTerminalOptions{}, err
	}
	options := agyTerminalOptions{workspace: workspace}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--model", "-m":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
				return agyTerminalOptions{}, errors.New("agy wrapper requires a model value after --model")
			}
			options.model = args[i+1]
			i++
		case "--conversation", "--resume", "-r":
			if i+1 >= len(args) || !worker.ValidID(args[i+1]) {
				return agyTerminalOptions{}, errors.New("agy wrapper requires a UUID after --conversation")
			}
			options.conversation = args[i+1]
			i++
		case "--cd":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
				return agyTerminalOptions{}, errors.New("agy wrapper requires a directory after --cd")
			}
			options.workspace, err = filepath.Abs(args[i+1])
			if err != nil {
				return agyTerminalOptions{}, err
			}
			i++
		case "--print", "--prompt", "-p":
			if options.oneShot || i+1 >= len(args) || args[i+1] == "" {
				return agyTerminalOptions{}, errors.New("agy wrapper requires one prompt after --print")
			}
			options.prompt, options.oneShot = args[i+1], true
			i++
		case "--prompt-interactive", "-i":
			// The bridge is interactive by default. Accept the native alias
			// so a shell wrapper does not bypass profile routing.
		case "--", "--help", "-h", "--version", "login", "logout", "models", "usage", "acp", "agentview":
			return agyTerminalOptions{}, errors.New("use the native agy command for administrative options")
		case "--continue", "-c":
			return agyTerminalOptions{}, errors.New("agy wrapper cannot infer the last conversation; use --conversation UUID")
		default:
			return agyTerminalOptions{}, fmt.Errorf("agy wrapper does not support option %q yet", arg)
		}
	}
	if !filepath.IsAbs(options.workspace) {
		return agyTerminalOptions{}, errors.New("agy wrapper requires an absolute workspace")
	}
	return options, nil
}

// Keep the small parser API available for callers that only need the relay
// identity and workspace fields.
func parseAGYTerminalArgs(args []string) (model, conversation, workspace string, err error) {
	options, err := parseAGYTerminalOptions(args)
	if err != nil {
		return "", "", "", err
	}
	return options.model, options.conversation, options.workspace, nil
}
