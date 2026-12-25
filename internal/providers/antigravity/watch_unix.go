//go:build linux || darwin

package antigravity

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"zss.local/zai/internal/manager/provider"
)

const (
	maxLogTail     = 64 << 10
	maxLogLine     = 8 << 10
	maxSessionLogs = 32
	maxWatchedLogs = maxSessionLogs*2 + 2
)

var (
	sessionLog  = regexp.MustCompile(`^cli-[0-9]{1,16}(?:_[0-9]{6})?\.log$`)
	glogPrefix  = regexp.MustCompile(`^(?:ERROR: logging before google\.Init: )?[IWEF][0-9]{4} [0-9:.]+ +[0-9]+ [a-zA-Z0-9_]+\.go:[0-9]+\] `)
	errorPrefix = regexp.MustCompile(`^(?:Run: attempt [0-9]+ failed \(|agent executor error: calling model: |API error \(attempt [0-9]+\): |Error: )`)
	quotaBanner = regexp.MustCompile(`(?i)^(?:individual quota reached|weekly quota reached(?: for this account)?|third-party quota reached|you have exhausted your quota on this model)(?:\.|\s|$)`)
	quotaRPC    = regexp.MustCompile(`^RESOURCE_EXHAUSTED(?: \(code 429\))?: (?i:(?:[a-z-]+ )?quota reached)(?:\.|\s|$)`)
)

// Only recognize native diagnostic prefixes and standalone quota banners.
// A generic 429, a quoted quota message in a capacity error or text inside
// a tool result must not cause a check.
func quotaError(line []byte) bool {
	if len(line) > maxLogLine || !utf8.Valid(line) {
		return false
	}
	line = bytes.TrimSpace(line)
	if prefix := glogPrefix.Find(line); prefix != nil {
		line = line[len(prefix):]
	}
	if prefix := errorPrefix.Find(line); prefix != nil {
		line = line[len(prefix):]
	}
	return quotaBanner.Match(line) || quotaRPC.Match(line)
}

// Native AGY logs are per process. Track by file identity, not directory
// order, so a second workspace cannot displace the first one's cursor.
type QuotaLogWatch struct {
	positions   []provider.LogPosition
	initialized bool
}

func (w *QuotaLogWatch) Reset() { *w = QuotaLogWatch{} }

func (w *QuotaLogWatch) Load(positions []provider.LogPosition) {
	w.Reset()
	if len(positions) <= maxWatchedLogs {
		w.positions = slices.Clone(positions)
		w.initialized = len(positions) != 0
	}
}

func (w *QuotaLogWatch) Positions() []provider.LogPosition { return slices.Clone(w.positions) }

func openWatchDir(parent int, name string) int {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
	if err != nil {
		return -1
	}
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Uid != uint32(os.Geteuid()) || stat.Mode&0022 != 0 {
		unix.Close(fd)
		return -1
	}
	return fd
}

func (w *QuotaLogWatch) Poll(home string) bool {
	previous := w.positions
	wasInitialized := w.initialized
	w.Reset()
	if !filepath.IsAbs(home) {
		return false
	}
	root := openWatchDir(unix.AT_FDCWD, home)
	if root < 0 {
		return false
	}
	defer unix.Close(root)
	hint := false
	poll := func(dir int, name string) {
		if pos, event := pollLog(dir, name, previous, wasInitialized); pos.Inode != 0 {
			w.positions = append(w.positions, pos)
			hint = hint || event
		}
	}
	// Depending on how the native CLI was launched, its live directory is
	// either $HOME/antigravity-cli or $HOME/.gemini/antigravity-cli. Inspect
	// both known locations and never enumerate arbitrary directories.
	roots := []int{root}
	if gemini := openWatchDir(root, ".gemini"); gemini >= 0 {
		defer unix.Close(gemini)
		roots = append(roots, gemini)
	}
	for _, candidate := range roots {
		cli := openWatchDir(candidate, cliDir)
		if cli < 0 {
			continue
		}
		defer unix.Close(cli)
		// cli.log is often a symlink. Never follow it. Inspect only AGY's own
		// timestamped logs in log/ and a plain cli.log on older installations.
		poll(cli, "cli.log")
		fd := openWatchDir(cli, "log")
		if fd < 0 {
			continue
		}
		logs := os.NewFile(uintptr(fd), "log")
		names, _ := logs.Readdirnames(4096)
		names = slices.DeleteFunc(names, func(name string) bool { return !sessionLog.MatchString(name) })
		slices.Sort(names)
		for i := len(names) - 1; i >= 0 && i >= len(names)-maxSessionLogs; i-- {
			poll(fd, names[i])
		}
		_ = logs.Close()
	}
	w.initialized = true
	return hint
}

func pollLog(dir int, name string, previous []provider.LogPosition, initialized bool) (provider.LogPosition, bool) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return provider.LogPosition{}, false
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 ||
		stat.Uid != uint32(os.Geteuid()) || stat.Mode&0022 != 0 {
		return provider.LogPosition{}, false
	}
	pos := provider.LogPosition{Device: uint64(stat.Dev), Inode: uint64(stat.Ino)}
	known := false
	for _, old := range previous {
		if old.Device == pos.Device && old.Inode == pos.Inode {
			pos.Offset = old.Offset
			known = true
			break
		}
	}
	if !known && !initialized {
		pos.Offset = stat.Size
	}
	if pos.Offset < 0 || pos.Offset >= stat.Size || stat.Size-pos.Offset > maxLogTail {
		pos.Offset = stat.Size
		return pos, false
	}
	// Peek behind the cursor to discard the end of any record that was
	// incomplete when a new file or an oversized burst was baselined.
	start := max(0, pos.Offset-1)
	data := make([]byte, stat.Size-start)
	if _, err := file.ReadAt(data, start); err != nil {
		return provider.LogPosition{}, false
	}
	skip := start < pos.Offset && data[0] != '\n'
	data = data[pos.Offset-start:]
	hint := false
	for {
		line, rest, complete := bytes.Cut(data, []byte{'\n'})
		if !complete {
			return pos, hint
		}
		if !skip && !hint && quotaError(line) {
			hint = true
		}
		pos.Offset += int64(len(line) + 1)
		data, skip = rest, false
	}
}
