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

func (s *Session) Turn(ctx context.Context, prompt string) (Result, error) {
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
		if s.process != nil && cfg != s.config {
			s.release()
		}
		if s.process == nil {
			if err := s.open(ctx, cfg); err != nil {
				s.release()
				return err
			}
		}
		result, err = s.process.Turn(ctx, prompt)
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
				return err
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

func (s *Session) open(ctx context.Context, cfg Config) error {
	if id := cfg.Conversation; id != "" {
		lease, err := acquireLease(s.Root, id)
		if err != nil {
			return err
		}
		s.lease = lease
		dir := historyDir(cfg.Home)
		if cfg.History.Source != "" {
			dir = cfg.History.Source
		}
		info, err := os.Lstat(filepath.Join(dir, id+".db"))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ErrHistory
		}
	}
	start := s.Start
	if start == nil {
		start = StartNative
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
