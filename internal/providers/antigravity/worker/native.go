//go:build linux || darwin || windows

package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"zss.local/zai/internal/providers/antigravity/failure"
)

type nativeProcess struct {
	pid          int
	job          uintptr
	stdin        io.WriteCloser
	stdout       *os.File
	diagnostics  failure.Diagnostics
	done         chan struct{}
	killOnce     sync.Once
	closeOnce    sync.Once
	turn         sync.Mutex
	conversation string
}

// StartNative starts an unmodified agent in a profile's private HOME. Its
// lifetime belongs to the caller, independent of the startup context.
func StartNative(ctx context.Context, cfg Config) (Process, error) {
	if cfg.Protocol == "acp" {
		return StartACP(ctx, cfg)
	}
	if cfg.Protocol != "" && cfg.Protocol != "stream-json" {
		return nil, ErrWorkerStart
	}
	args := []string{"--no-server", "--disable-slash-commands", "--input-format", "stream-json", "--output-format", "stream-json"}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	if cfg.Conversation != "" {
		args = append(args, "--conversation", cfg.Conversation)
	}
	return startProcess(ctx, cfg, args)
}

// Both protocols must run with the same private home, history mapping and
// process lifetime. In particular ACP must not inherit ambient credentials.
func startProcess(ctx context.Context, cfg Config, args []string) (*nativeProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var path string
	var err error
	if cfg.Binary == "" || cfg.Binary == "agy" {
		path, err = NativeExecutable()
	} else {
		path, err = exec.LookPath(cfg.Binary)
	}
	if err != nil || !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: Antigravity CLI is unavailable", ErrWorkerStart)
	}
	home := filepath.Dir(cfg.Home)
	info, err := os.Lstat(cfg.Home)
	if err != nil || !info.IsDir() || cfg.Home != filepath.Join(home, ".gemini") ||
		!filepath.IsAbs(home) || !filepath.IsAbs(cfg.Workspace) {
		return nil, fmt.Errorf("%w: invalid profile or workspace", ErrWorkerStart)
	}
	if strings.HasPrefix(cfg.Model, "-") || strings.ContainsAny(cfg.Model, "\x00\r\n") {
		return nil, fmt.Errorf("%w: invalid model", ErrWorkerStart)
	}
	if cfg.Conversation != "" && !ValidID(cfg.Conversation) {
		return nil, ErrHistory
	}
	temp, err := privateTemp(home)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot prepare private temporary directory", ErrWorkerStart)
	}
	cmd := exec.Command(path, args...)
	if cfg.History.Source != "" {
		cmd, err = cfg.History.Command(path, args)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid history mapping", ErrWorkerStart)
		}
	}
	cmd.Dir = cfg.Workspace
	// No ambient API key, gateway, proxy, desktop keyring or session bus.
	// The agent owns its own credentials and native permission decisions.
	prepare(cmd, home, temp)
	// Own stdout separately so Wait cannot discard a final buffered result.
	// Bound Wait even if a descendant inherits the diagnostics pipe.
	p := &nativeProcess{done: make(chan struct{}), conversation: cfg.Conversation}
	cmd.Stderr = &p.diagnostics
	cmd.WaitDelay = 250 * time.Millisecond
	rd, wr, err := os.Pipe()
	if err != nil {
		return nil, ErrWorkerStart
	}
	defer wr.Close()
	cmd.Stdout = wr
	in, err := cmd.StdinPipe()
	if err != nil {
		rd.Close()
		return nil, ErrWorkerStart
	}
	if cmd.Start() != nil {
		in.Close()
		rd.Close()
		return nil, ErrWorkerStart
	}
	p.pid, p.stdin, p.stdout = cmd.Process.Pid, in, rd
	if err := p.attach(); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		rd.Close()
		return nil, ErrWorkerStart
	}
	go p.reap(cmd)
	if err := ctx.Err(); err != nil {
		p.abort()
		p.Close()
		return nil, err
	}
	return p, nil
}

// privateTemp keeps tool scratch files and temporary sockets inside the
// selected profile. The worker environment is deliberately scrubbed, so the
// platform default temporary directory would otherwise be inherited on some
// systems (especially Windows).
func privateTemp(home string) (string, error) {
	temp := filepath.Join(home, ".tmp")
	if err := os.MkdirAll(temp, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(temp)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("private temporary path is not a directory")
	}
	if err := os.Chmod(temp, 0700); err != nil {
		return "", err
	}
	return temp, nil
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
	if len(prompt) > 4<<20 || !utf8.ValidString(prompt) {
		return Result{}, errors.New("Antigravity requires a valid UTF-8 prompt of at most 4 MiB")
	}
	if !p.turn.TryLock() {
		return Result{}, ErrConversationBusy
	}
	defer p.turn.Unlock()
	if p.conversation != "" {
		p.diagnostics.Reset()
	}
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
		var issue *TurnError
		if errors.As(err, &issue) && ctx.Err() == nil {
			// Give the CLI a brief chance to flush its final diagnostic.
			p.stdin.Close()
			select {
			case <-p.done:
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
		p.abort()
		p.Close()
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if issue != nil {
			issue.supplement(p.diagnostics.Info())
			return Result{}, issue
		}
		if errors.Is(err, ErrWorkerFailed) {
			return Result{}, err
		}
		return Result{}, ErrWorkerStream
	}
	p.conversation = result.Conversation
	return result, nil
}
