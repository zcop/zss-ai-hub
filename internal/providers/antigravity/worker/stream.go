package worker

import (
	"context"
	"errors"
)

var ErrDecisionCancelled = errors.New("Antigravity decision cancelled")

// Event is a live update from one native session. Tool arguments and outputs
// stay in the adapter. Only a pending permission carries a reviewable action.
type Event struct {
	Kind         string     `json:"event"`
	Conversation string     `json:"conversation_id,omitempty"`
	Text         string     `json:"text,omitempty"`
	ToolCallID   string     `json:"tool_call_id,omitempty"`
	ToolName     string     `json:"tool_name,omitempty"`
	Status       string     `json:"status,omitempty"`
	Questions    []Question `json:"questions,omitempty"`
	Detail       string     `json:"detail,omitempty"`
}

type Question struct {
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	MultiSelect bool     `json:"is_multi_select"`
}

// EventSink returns the user's answer for a question or a one-time permission
// choice. For all other events the return string is ignored. Implementations
// waiting for input must honor cancellation, including loss of the worker.
type EventSink func(context.Context, Event) (string, error)

type StreamingProcess interface {
	Process
	ConversationID() string
	TurnStream(context.Context, string, EventSink) (Result, error)
}
