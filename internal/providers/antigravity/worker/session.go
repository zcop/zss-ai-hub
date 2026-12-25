package worker

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Session owns one frontend's process and conversation. Selection is read
// after acquiring the shared turn lock, even when a process is warm.
type Session struct {
	Root    string
	Select  func(context.Context) (Config, error)
	Start   StartFunc
	Idle    time.Duration
	mu      sync.Mutex
	process Process
	config  Config
	store   os.FileInfo
	lease   io.Closer
	timer   *time.Timer
	closed  bool
}

func (s *Session) release() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.process != nil {
		s.process.Close()
		s.process = nil
	}
	if s.lease != nil {
		s.lease.Close()
		s.lease = nil
	}
}

func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.release()
}

// BindConversation pins an explicit resume to its original store before
// model routing can change the active profile. It never starts a process.
func (s *Session) BindConversation(ctx context.Context, id string, home func(context.Context) (string, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config.Conversation != "" {
		return nil
	}
	if !ValidID(id) {
		return ErrHistory
	}
	return withTurnLock(ctx, s.Root, func() error {
		root, err := home(ctx)
		if err != nil {
			return err
		}
		cfg := Config{Home: filepath.Join(root, ".gemini"), Conversation: id}
		cfg.History, err = ResolveHistory(cfg.Home)
		if err != nil {
			return err
		}
		if err := s.checkHistory(cfg); err != nil {
			return err
		}
		s.config = cfg
		return nil
	})
}

func (s *Session) Turn(ctx context.Context, prompt string) (Result, error) {
	return s.TurnStream(ctx, prompt, nil)
}

// TurnStream is the event-capable counterpart to Turn. A streaming process
// owns the ACP session and calls sink for each safe live update. The session
// lock remains held while a decision is pending, so profile switching and
// concurrent prompts cannot detach the worker from its conversation.
func (s *Session) TurnStream(ctx context.Context, prompt string, sink EventSink) (Result, error) {
	if !s.mu.TryLock() {
		return Result{}, ErrConversationBusy
	}
	defer s.mu.Unlock()
	if s.closed {
		return Result{}, ErrWorkerFailed
	}
	var result Result
	err := withTurnLock(ctx, s.Root, func() error {
		cfg, err := s.Select(ctx)
		if err != nil {
			s.release()
			return err
		}
		if s.config.Conversation != "" {
			cfg.Conversation = s.config.Conversation
		}
		_, streaming := s.process.(StreamingProcess)
		if s.process != nil && (cfg != s.config || streaming != (sink != nil)) {
			s.release()
		}
		if s.process == nil {
			if err := s.open(ctx, cfg, sink != nil); err != nil {
				s.release()
				return err
			}
		}
		if sink != nil {
			stream, ok := s.process.(StreamingProcess)
			if !ok {
				s.release()
				return ErrWorkerStart
			}
			result, err = stream.TurnStream(ctx, prompt, sink)
		} else {
			result, err = s.process.Turn(ctx, prompt)
		}
		if err != nil {
			s.release()
			return err
		}
		if !nativeConversation(result.Conversation, cfg.Conversation) {
			s.release()
			return ErrWorkerFailed
		}
		if s.lease == nil {
			s.lease, err = acquireLease(s.Root, result.Conversation)
			if err != nil {
				s.release()
				// The first turn already ran. A lease conflict here must
				// never be reported as a safe pre-delivery rejection.
				return ErrWorkerFailed
			}
		}
		s.config.Conversation = result.Conversation
		s.scheduleIdle()
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

func (s *Session) open(ctx context.Context, cfg Config, streaming bool) error {
	if id := cfg.Conversation; id != "" {
		lease, err := acquireLease(s.Root, id)
		if err != nil {
			return err
		}
		s.lease = lease
	}
	if err := s.checkHistory(cfg); err != nil {
		return err
	}
	start := s.Start
	if start == nil {
		start = StartNative
		if streaming {
			start = StartACP
		}
	}
	p, err := start(ctx, cfg)
	if err != nil {
		return err
	}
	s.process = p
	s.config = cfg
	return nil
}

func (s *Session) scheduleIdle() {
	if s.timer != nil {
		s.timer.Stop()
	}
	idle := s.Idle
	if idle <= 0 {
		idle = DefaultIdle
	}
	var timer *time.Timer
	timer = time.AfterFunc(idle, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.timer == timer {
			s.release()
		}
	})
	s.timer = timer
}
