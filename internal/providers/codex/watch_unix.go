//go:build linux || darwin

package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"zss.local/zai/internal/manager/provider"
)

// Only follow these fixed diagnostic files. Never enumerate log directories
// or open session records, conversation stores or rotated archives.
var watchLogs = [...]string{"codex-tui.log", "codex.log", "log/codex-tui.log", "log/codex.log"}

const (
	maxLogTail = 64 << 10
	maxLogLine = 8 << 10
)

// No text is persisted between polls, only file identity and byte positions.
type QuotaLogWatch struct {
	cursors [len(watchLogs)]logCursor
}

type logCursor struct {
	provider.LogPosition
}

func (w *QuotaLogWatch) Reset() { *w = QuotaLogWatch{} }

func (w *QuotaLogWatch) Load(positions []provider.LogPosition) {
	w.Reset()
	for i, p := range positions {
		if i >= len(w.cursors) {
			break
		}
		if p.Offset >= 0 {
			w.cursors[i].LogPosition = p
		}
	}
}

func (w *QuotaLogWatch) Positions() []provider.LogPosition {
	positions := make([]provider.LogPosition, len(w.cursors))
	for i, c := range w.cursors {
		positions[i] = c.LogPosition
	}
	return positions
}

func (w *QuotaLogWatch) Poll(home string) bool {
	if !filepath.IsAbs(home) {
		w.Reset()
		return false
	}
	const flags = unix.O_DIRECTORY | unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	root, err := unix.Open(home, flags, 0)
	if err != nil {
		w.Reset()
		return false
	}
	defer unix.Close(root)
	logDir, _ := unix.Openat(root, "log", flags, 0)
	if logDir >= 0 {
		defer unix.Close(logDir)
	}
	hint := false
	for i, path := range watchLogs {
		dir := root
		if strings.HasPrefix(path, "log/") {
			dir = logDir
		}
		if w.cursors[i].poll(dir, filepath.Base(path)) {
			hint = true
		}
	}
	return hint
}

func (c *logCursor) poll(dir int, name string) bool {
	if dir < 0 {
		*c = logCursor{}
		return false
	}
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		*c = logCursor{}
		return false
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	info, err := file.Stat()
	var stat unix.Stat_t
	if err != nil || !info.Mode().IsRegular() || !ownedByUser(info) || info.Mode().Perm()&0o022 != 0 ||
		unix.Fstat(fd, &stat) != nil || stat.Nlink != 1 {
		*c = logCursor{}
		return false
	}
	// Baseline every new inode at EOF. Skip a burst exceeding the per-file
	// limit rather than starting to parse halfway through a record.
	dev, inode := uint64(stat.Dev), uint64(stat.Ino)
	if c.Device != dev || c.Inode != inode || info.Size() < c.Offset || info.Size()-c.Offset > maxLogTail {
		c.LogPosition = provider.LogPosition{Device: dev, Inode: inode, Offset: info.Size()}
		return false
	}
	if info.Size() == c.Offset {
		return false
	}
	data := make([]byte, info.Size()-c.Offset)
	if _, err := file.ReadAt(data, c.Offset); err != nil {
		*c = logCursor{}
		return false
	}
	hint := false
	for {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			break // Leave an incomplete line on disk until the next poll.
		}
		if !hint && end <= maxLogLine && quotaError(data[:end]) {
			hint = true
		}
		c.Offset += int64(end + 1)
		data = data[end+1:]
	}
	return hint
}

// Recognize explicit machine fields only. Never search text for a phrase,
// parse a nested message, or treat a generic 429 as exhausted quota.
func quotaError(line []byte) bool {
	type failure struct {
		Code string
		Type string
	}
	var event struct {
		Type, Code, Level, Target string
		Error                     failure
		Response                  struct{ Error failure }
		Fields                    struct {
			ErrorCode string `json:"error_code"`
		}
		Role, Content, Payload, Input, Prompt, Item, Message json.RawMessage
	}
	if !utf8.Valid(line) || json.Unmarshal(line, &event) != nil || event.Role != nil || event.Content != nil ||
		event.Payload != nil || event.Input != nil || event.Prompt != nil || event.Item != nil || event.Message != nil {
		return false
	}
	isQuota := func(code string) bool {
		switch code {
		case "usage_limit_reached", "quota_exhausted", "insufficient_quota":
			return true
		}
		return false
	}
	switch event.Type {
	case "error":
		return isQuota(event.Code) || isQuota(event.Error.Code) || isQuota(event.Error.Type)
	case "response.failed":
		return isQuota(event.Response.Error.Code) || isQuota(event.Response.Error.Type)
	case "":
		return (event.Level == "ERROR" || event.Level == "WARN") &&
			(strings.HasPrefix(event.Target, "codex_core::") || strings.HasPrefix(event.Target, "codex_api::")) &&
			isQuota(event.Fields.ErrorCode)
	}
	return false
}
