package tui

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"unicode"

	"zss.local/zai/internal/providers/antigravity/worker"
	"zss.local/zai/internal/relay/commands/syntax"
)

// AGYTerminalSink renders one turn, including any question round trips. Only
// assistant text counts towards the final answer. Tool and thinking activity
// must never suppress a fallback response or an error after partial output.
func AGYTerminalSink(read func(context.Context) (string, error), out io.Writer) worker.EventSink {
	var streamed, midline, thinking bool
	return func(ctx context.Context, event worker.Event) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if event.Kind == "text" {
			text := AGYTerminalText(event.Text)
			if text == "" {
				return "", nil
			}
			streamed, midline, thinking = true, !strings.HasSuffix(text, "\n"), false
			_, err := io.WriteString(out, text)
			return "", err
		}
		if midline {
			if _, err := io.WriteString(out, "\n"); err != nil {
				return "", err
			}
			midline = false
		}
		if event.Kind == "thinking" && thinking {
			return "", nil
		}
		thinking = event.Kind == "thinking"
		var err error
		switch event.Kind {
		case "thinking":
			_, err = fmt.Fprintln(out, "  Thinking…")
		case "tool":
			_, err = fmt.Fprintf(out, "  • %s  %s\n", agyTerminalLabel(event.ToolName), agyTerminalLabel(strings.ReplaceAll(event.Status, "_", " ")))
		case "question":
			return agyAsk(ctx, event.Questions, read, out)
		case "permission":
			return agyPermission(ctx, event, read, out)
		case "result":
			if !streamed || event.Status == "ERROR" {
				text := AGYTerminalText(event.Text)
				if text != "" {
					_, err = fmt.Fprintln(out, strings.TrimSuffix(text, "\n"))
				}
			}
		}
		return "", err
	}
}

// A fresh challenge prevents pasted or queued text from granting permission.
func agyPermission(ctx context.Context, event worker.Event, read func(context.Context) (string, error), out io.Writer) (string, error) {
	if strings.TrimSpace(event.ToolName) == "" || strings.TrimSpace(event.Detail) == "" {
		return "reject_once", nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	challenge := fmt.Sprintf("allow %06d", n)
	_, err = fmt.Fprintf(out, "AGY requests permission for %s\n  %s\nType %s to approve once or press Enter to deny\n> ",
		agyTerminalLabel(event.ToolName), agyTerminalLabel(event.Detail), challenge)
	if err != nil {
		return "", err
	}
	answer, err := agyDecisionInput(ctx, read, out)
	if err != nil {
		return "", err
	}
	if answer == challenge {
		return "allow_once", nil
	}
	return "reject_once", nil
}

func agyDecisionInput(ctx context.Context, read func(context.Context) (string, error), out io.Writer) (string, error) {
	for {
		line, err := read(ctx)
		if err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line = strings.TrimSpace(line)
		if line == "/cancel" {
			return "", worker.ErrDecisionCancelled
		}
		if _, local := syntax.Match(line); !local {
			return line, nil
		}
		if _, err := fmt.Fprint(out, "Answer the pending decision or type /cancel before running a command.\n> "); err != nil {
			return "", err
		}
	}
}

func agyAsk(ctx context.Context, questions []worker.Question, read func(context.Context) (string, error), out io.Writer) (string, error) {
	if len(questions) == 0 {
		return "", worker.ErrDecisionCancelled
	}
	answers := make([]string, len(questions))
	for i, q := range questions {
		var prompt strings.Builder
		if len(questions) > 1 {
			fmt.Fprintf(&prompt, "[%d/%d] ", i+1, len(questions))
		}
		fmt.Fprintln(&prompt, agyTerminalLabel(q.Question))
		for j, option := range q.Options {
			fmt.Fprintf(&prompt, "  %d. %s\n", j+1, agyTerminalLabel(option))
		}
		if len(q.Options) == 0 {
			prompt.WriteString("Write an answer")
		} else if q.MultiSelect {
			prompt.WriteString("Choose numbers separated by commas or write an answer")
		} else {
			prompt.WriteString("Choose a number or write an answer")
		}
		prompt.WriteString(" (/cancel to stop)\n> ")
		if _, err := io.WriteString(out, prompt.String()); err != nil {
			return "", err
		}
		for {
			line, err := agyDecisionInput(ctx, read, out)
			if err != nil {
				return "", err
			}
			answer := agyAnswer(q, line)
			if answer != "" && !strings.HasPrefix(answer, "/") {
				if len(questions) > 1 {
					answer = fmt.Sprintf("A%d: %s", i+1, answer)
				}
				answers[i] = answer
				break
			}
			if _, err := fmt.Fprint(out, "Enter a listed choice or a written answer (/cancel to stop)\n> "); err != nil {
				return "", err
			}
		}
	}
	return strings.Join(answers, "\n"), nil
}

func agyAnswer(q worker.Question, line string) string {
	if len(q.Options) == 0 || strings.Trim(line, "0123456789, ") != "" {
		return line
	}
	parts := strings.Split(line, ",")
	if !q.MultiSelect && len(parts) > 1 {
		return ""
	}
	seen := make(map[int]bool)
	for i, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 || n > len(q.Options) || seen[n] {
			return ""
		}
		seen[n] = true
		parts[i] = q.Options[n-1]
	}
	return strings.Join(parts, ", ")
}

// AGYTerminalText keeps printable content and layout, excluding terminal controls.
func AGYTerminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsGraphic(r) {
			return r
		}
		return -1
	}, text)
}

// Escape embedded controls in choices and actions so the user sees what a
// selection would actually send, even when it contains terminal escapes.
func agyTerminalLabel(text string) string {
	for _, r := range text {
		if !unicode.IsGraphic(r) {
			return strconv.Quote(text)
		}
	}
	return text
}
