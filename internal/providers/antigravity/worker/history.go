package worker

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"zss.local/zai/internal/platform/history"
)

const historyMarker = ".zai-history-source"

func historyDir(gemini string) string {
	return filepath.Join(gemini, "antigravity-cli", "conversations")
}

// A copied conversation ID in a second private home may have diverged.
// Only resume across profiles when both use the same verified directory.
// Keep its identity even after the worker is idle or a switch is rejected.
func (s *Session) checkHistory(cfg Config) error {
	dir := cfg.History.Source
	if dir == "" {
		dir = historyDir(cfg.Home)
	}
	store, err := os.Stat(dir)
	if err != nil || !store.IsDir() {
		return ErrHistory
	}
	if cfg.Conversation != "" {
		if s.store != nil && !os.SameFile(s.store, store) {
			return ErrHistory
		}
		info, err := os.Lstat(filepath.Join(dir, cfg.Conversation+".db"))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ErrHistory
		}
	}
	s.store = store
	return nil
}

func realHistory(create bool) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", history.ErrMapping
	}
	path, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", history.ErrMapping
	}
	for _, part := range []string{".gemini", "antigravity-cli", "conversations"} {
		path = filepath.Join(path, part)
		if create {
			if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
			return "", history.ErrMapping
		}
	}
	return path, nil
}

// StageHistory runs before the private home is published. Only the source
// is pinned, since the staging directory will be renamed at commit.
func StageHistory(home string, shared bool) error {
	target := historyDir(filepath.Join(home, ".gemini"))
	if !shared {
		return os.Mkdir(target, 0700)
	}
	source, err := realHistory(true)
	if err != nil {
		return err
	}
	mapping := history.Mapping{Source: source, Target: target}
	if err = mapping.Attach(); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(home, historyMarker), []byte(source), 0600); err != nil {
		return errors.Join(err, mapping.Detach())
	}
	return nil
}

// ResolveHistory never infers sharing from an arbitrary symlink. Pre-mount
// Linux profiles keep their original ZAI-managed history without migration.
func ResolveHistory(gemini string) (history.Mapping, error) {
	home := filepath.Dir(gemini)
	target := historyDir(gemini)
	marker := filepath.Join(home, historyMarker)
	st, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		info, err := os.Lstat(target)
		if err != nil {
			return history.Mapping{}, history.ErrMapping
		}
		if info.IsDir() && (runtime.GOOS == "windows" || info.Mode().Perm() == 0700) {
			return history.Mapping{}, nil
		}
		if runtime.GOOS == "linux" {
			legacy := filepath.Join(filepath.Dir(home), ".shared-conversations")
			if link, err := os.Readlink(target); err == nil && link == legacy {
				fi, err := os.Lstat(legacy)
				if err == nil && fi.IsDir() && fi.Mode().Perm()&0077 == 0 {
					return history.Mapping{}, nil
				}
			}
		}
		return history.Mapping{}, history.ErrMapping
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 32768 {
		return history.Mapping{}, history.ErrMapping
	}
	file, err := os.Open(marker)
	if err != nil {
		return history.Mapping{}, history.ErrMapping
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 32769))
	if err != nil {
		return history.Mapping{}, history.ErrMapping
	}
	source, err := realHistory(false)
	if err != nil || string(raw) != source && !(runtime.GOOS == "windows" && strings.EqualFold(string(raw), source)) {
		return history.Mapping{}, history.ErrMapping
	}
	m := history.Mapping{Source: source, Target: target}
	return m, m.Verify()
}
