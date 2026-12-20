// Package diagnostics records bounded, local operation results. No interface
// accepts arbitrary log fields, error messages, profile names or arguments.
package diagnostics

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
)

// Version defaults to the local build version. Release builds set it from
// the Git tag with the Go linker's -X flag.
var Version = "0.0.1"

// classify is shared by the writer and the reader. Never pass through a
// command name from argv or a stored event without matching this list.
func classify(command string) (component, provider string) {
	switch command {
	case "accounts":
		return "cli", "codex"
	case "import", "login", "relogin", "launch", "enable", "disable", "rename",
		"remove", "restore", "whoami", "switch", "usage", "models", "start", "stop", "restart", "status":
		// The verb alone cannot identify the target. In particular, a
		// rejected provider selection must never be attributed to Codex.
		return "cli", ""
	case "dashboard":
		return "tui", "codex"
	case "monitor", "refresh":
		return "monitor", "codex"
	default:
		return "", ""
	}
}

// Run wraps the command entry point. The CLI owns all normal output. Help,
// discovery and doctor remain read-only. Logging failures never affect status.
func Run(command string, stderr io.Writer, run func() int) (code int) {
	switch command {
	case "--run-monitor":
		command = "monitor"
	case "monitor", "refresh":
		command = ""
	}
	defer func() {
		outcome := "ok"
		switch {
		case recover() != nil:
			code, outcome = 1, "panic"
			fmt.Fprintln(stderr, "zai: internal error")
		case code == 130:
			outcome = "interrupted"
		case code != 0:
			outcome = "failed"
		}
		if id := record(command, outcome); id != "" && code != 0 && code != 130 {
			fmt.Fprintln(stderr, "zai: operation", id)
		}
	}()
	return run()
}

type refreshFunc = func(context.Context) (bool, error)

// MonitorRefresh wraps the detached worker's goroutine. Idle polls do not
// produce log entries. Never continue using the manager after a worker panic.
func MonitorRefresh(refresh refreshFunc) refreshFunc {
	return func(ctx context.Context) (bool, error) {
		defer func() {
			if recover() != nil {
				record("refresh", "panic")
				os.Exit(1)
			}
		}()
		checked, err := refresh(ctx)
		switch {
		case ctx.Err() != nil:
		case !checked && errors.Is(err, manager.ErrUsageUnhealthy):
			// The check was already logged. The worker is polling recovery.
		case err != nil:
			record("refresh", "failed")
		case checked:
			record("refresh", "ok")
		}
		return checked, err
	}
}

func operationID() string {
	var random [8]byte
	rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

func record(command, outcome string) string {
	component, provider := classify(command)
	if component == "" {
		if outcome != "panic" {
			return ""
		}
		component, command = "cli", "unknown"
	}
	id := operationID()
	level := slog.LevelInfo
	if outcome == "failed" || outcome == "panic" {
		level = slog.LevelError
	}
	entry := slog.NewRecord(time.Now().UTC(), level, "operation", 0)
	entry.Add("operation_id", id, "component", component, "command", command, "version", Version, "outcome", outcome)
	if provider != "" {
		entry.Add("provider", provider)
	}
	if outcome == "panic" {
		entry.Add("frames", frames())
	}
	if !writeRecord(entry) {
		return ""
	}
	return id
}

func writeRecord(entry slog.Record) bool {
	var line bytes.Buffer
	handler := slog.NewJSONHandler(&line, nil)
	return handler.Handle(context.Background(), entry) == nil && appendLog(line.Bytes())
}

// Only compiled ZAI function names and line numbers go into the local log.
// Panic values, arguments, source paths and third-party frames are excluded.
func frames() []string {
	var pcs [32]uintptr
	n := runtime.Callers(3, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	var trace []string
	for len(trace) < 12 {
		f, more := frames.Next()
		name, own := strings.CutPrefix(f.Function, "zss.local/zai/internal/")
		if own || strings.HasPrefix(name, "main.") {
			if i := strings.LastIndexByte(name, '/'); i >= 0 {
				name = name[i+1:]
			}
			if len(name) <= 96 {
				trace = append(trace, fmt.Sprintf("%s:%d", name, f.Line))
			}
		}
		if !more {
			break
		}
	}
	return trace
}
