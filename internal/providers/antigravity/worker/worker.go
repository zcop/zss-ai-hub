// Package worker owns native Antigravity processes. Each frontend has at most
// one persistent process. A conversation can outlive any number of processes.
package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"zss.local/zai/internal/platform/history"
)

var (
	ErrConversationBusy = errors.New("another worker owns this conversation, close that frontend or wait for its idle timeout")
	ErrSwitchBusy       = errors.New("Antigravity is processing a turn or switching profiles, retry when idle")
	ErrWorkerFailed     = errors.New("Antigravity worker stopped, review any tool effects before continuing")
	ErrWorkerStart      = errors.New("cannot start the Antigravity worker, check the CLI and workspace")
	ErrWorkerStream     = fmt.Errorf("incomplete response stream: %w", ErrWorkerFailed)
	ErrWorkerProtocol   = fmt.Errorf("invalid worker response: %w", ErrWorkerFailed)
	ErrWorkerMismatch   = fmt.Errorf("unexpected conversation ID: %w", ErrWorkerFailed)
	ErrQuotaRejected    = fmt.Errorf("model quota rejected: %w", ErrWorkerFailed)
	ErrHistory          = errors.New("conversation unavailable in this profile, switch back or start a new chat")
)

const DefaultIdle = 5 * time.Minute

// Config is compared in full before reusing a process. Activation changes even
// if a profile is switched away and back between two prompts.
type Config struct {
	CredentialVersion                            string `json:"-"`
	History                                      history.Mapping
	Binary, Workspace, Home, Conversation, Model string
	Protocol                                     string
	Profile                                      string
	Activation                                   int64
}

type Result struct {
	Conversation string `json:"conversation_id"`
	Response     string `json:"response"`
}

type Process interface {
	Turn(context.Context, string) (Result, error)
	Close() error
}

type StartFunc func(context.Context, Config) (Process, error)

// A conversation ID is also a file name. Accept one spelling only.
func ValidID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}
