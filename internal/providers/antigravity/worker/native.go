//go:build linux || darwin || windows

package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type nativeProcess struct {
	pid          int
	job          uintptr
	stdin        io.WriteCloser
	stdout       *os.File
	done         chan struct{}
	killOnce     sync.Once
	closeOnce    sync.Once
	turn         sync.Mutex
	conversation string
}

// StartNative starts an unmodified agent in a profile's private HOME. Its
// lifetime belongs to the caller, independent of the startup context.
func StartNative(ctx context.Context, cfg Config) (Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Binary == "" {
		cfg.Binary = "agy"
	}
	path, err := exec.LookPath(cfg.Binary)
	if err != nil || !filepath.IsAbs(path) {
		return nil, errors.New("cannot find the Antigravity CLI")
	}
	home := filepath.Dir(cfg.Home)
	info, err := os.Lstat(cfg.Home)
	if err != nil || !info.IsDir() || cfg.Home != filepath.Join(home, ".gemini") ||
		!filepath.IsAbs(home) || !filepath.IsAbs(cfg.Workspace) {
		return nil, errors.New("invalid Antigravity profile or workspace")
	}
	args := []string{"--no-server", "--disable-slash-commands", "--input-format", "stream-json", "--output-format", "stream-json"}
	if cfg.Model != "" {
		if strings.HasPrefix(cfg.Model, "-") || strings.ContainsAny(cfg.Model, "\x00\r\n") {
			return nil, errors.New("invalid Antigravity model")
		}
		args = append(args, "--model", cfg.Model)
	}
	if cfg.Conversation != "" {
		if !nativeConversation(cfg.Conversation, "") {
			return nil, errors.New("invalid Antigravity conversation ID")
		}
		args = append(args, "--conversation", cfg.Conversation)
	}
	cmd := exec.Command(path, args...)
	if cfg.History.Source != "" {
		cmd, err = cfg.History.Command(path, args)
		if err != nil {
			return nil, err
		}
	}
	cmd.Dir = cfg.Workspace
	// No ambient API key, gateway, proxy, desktop keyring or session bus.
	// The agent owns its own credentials and native permission decisions.
	prepare(cmd, home)
	// Own stdout separately so Wait cannot discard a final buffered result.
	// Leaving stderr nil discards arbitrary private diagnostics.
	rd, wr, err := os.Pipe()
	if err != nil {
		return nil, ErrWorkerFailed
	}
	defer wr.Close()
	cmd.Stdout = wr
	in, err := cmd.StdinPipe()
	if err != nil {
		rd.Close()
		return nil, ErrWorkerFailed
	}
	if cmd.Start() != nil {
		in.Close()
		rd.Close()
		return nil, ErrWorkerFailed
	}
	p := &nativeProcess{pid: cmd.Process.Pid, stdin: in, stdout: rd, done: make(chan struct{}), conversation: cfg.Conversation}
	if err := p.attach(); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		rd.Close()
		return nil, err
	}
	go p.reap(cmd)
	if err := ctx.Err(); err != nil {
		p.abort()
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *nativeProcess) abort() {
	p.killGroup()
	p.stdout.Close()
	p.stdin.Close()
}

// Close offers a clean EOF between turns. A stuck process cannot delay a
// profile switch indefinitely. Always reap before releasing ownership.
func (p *nativeProcess) Close() error {
	p.closeOnce.Do(func() {
		p.stdin.Close()
		select {
		case <-p.done:
		case <-time.After(time.Second):
			p.killGroup()
			<-p.done
		}
		p.stdout.Close()
	})
	return nil
}

func (p *nativeProcess) Turn(ctx context.Context, prompt string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(prompt) > 4<<20 || !utf8.ValidString(prompt) || !p.turn.TryLock() {
		return Result{}, ErrWorkerFailed
	}
	defer p.turn.Unlock()
	stop := context.AfterFunc(ctx, p.abort)
	input := map[string]any{"event": "user", "message": map[string]string{"role": "user", "content": prompt}}
	var result Result
	err := json.NewEncoder(p.stdin).Encode(input)
	if err == nil {
		result, err = nativeResult(p.stdout, p.conversation)
	}
	if !stop() || err != nil || ctx.Err() != nil {
		// A partial turn may already have executed tools. Never reuse the
		// process or retry its prompt after a failed or cancelled exchange.
		p.abort()
		p.Close()
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, ErrWorkerFailed
	}
	p.conversation = result.Conversation
	return result, nil
}
