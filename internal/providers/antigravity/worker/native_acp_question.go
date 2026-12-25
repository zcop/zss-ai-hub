//go:build linux || darwin || windows

package worker

import (
	"fmt"
	"strings"
)

// AGY sends ask_question as a tool call, followed by a pending update and
// a text copy of the picker. It completes that same call in the next prompt.
type acpQuestion struct {
	answered  string // completion expected from the previous prompt
	completed bool
	pending   *Event
	echo      string
	matched   int
}

func (q *acpQuestion) update(ev Event) (Event, error) {
	switch ev.Kind {
	case "text":
		ev.Text = q.filterEcho(ev.Text)
		if ev.Text == "" {
			return Event{}, nil
		}
		return ev, nil
	case "question", "tool":
	default:
		return ev, nil
	}

	// ACP updates can omit the tool name. Match them only by call ID, so
	// a background task can keep reporting activity alongside a question.
	if q.answered != "" && ev.ToolCallID == q.answered {
		if ev.Status == "completed" {
			q.completed = true
		}
		return Event{}, nil
	}
	if q.pending != nil && ev.ToolCallID == q.pending.ToolCallID {
		switch ev.Status {
		case "pending":
			q.pending.Status = "pending"
		case "completed", "failed", "cancelled":
			q.pending = nil
		}
		return Event{}, nil
	}
	if ev.Kind != "question" {
		return ev, nil
	}
	if strings.TrimSpace(ev.ToolCallID) == "" {
		return Event{}, ErrWorkerProtocol
	}
	if ev.Status != "pending" && ev.Status != "in_progress" {
		return Event{}, nil
	}
	// The answer transport can submit only one choice for one picker.
	if q.pending != nil || len(ev.Questions) != 1 {
		return Event{}, ErrWorkerProtocol
	}
	q.pending = &ev
	var echo strings.Builder
	fmt.Fprintf(&echo, "\n%s\n", ev.Questions[0].Question)
	for i, option := range ev.Questions[0].Options {
		fmt.Fprintf(&echo, "- [%d] %s\n", i+1, option)
	}
	q.echo = echo.String()
	return Event{}, nil
}

// Suppress only the AGY picker echo, even when it arrives in fragments.
// Other assistant text should reach the frontend immediately.
func (q *acpQuestion) filterEcho(text string) string {
	if q.echo == "" {
		return text
	}
	if q.matched > 0 {
		remaining := q.echo[q.matched:]
		if strings.HasPrefix(remaining, text) {
			q.matched += len(text)
			if q.matched == len(q.echo) {
				q.echo, q.matched = "", 0
			}
			return ""
		}
		if strings.HasPrefix(text, remaining) {
			q.echo, q.matched = "", 0
			return text[len(remaining):]
		}
		text = q.partialEcho() + text
		q.matched = 0
	}
	if before, after, found := strings.Cut(text, q.echo); found {
		q.echo = ""
		return before + after
	}
	if strings.HasPrefix(q.echo, text) {
		q.matched = len(text)
		return ""
	}
	return text
}

func (q *acpQuestion) partialEcho() string {
	return q.echo[:q.matched]
}
