package tui

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	importPathLimit = 4096
	importPathHint  = "Enter one path ending in .gemini."
)

func importFolder(text string) string {
	path := strings.TrimSpace(text)
	if len(path) > 1 && (path[0] == '"' || path[0] == '\'') && path[len(path)-1] == path[0] {
		path = path[1 : len(path)-1]
	}
	path = filepath.FromSlash(path)
	if filepath.Base(path) != ".gemini" || !utf8.ValidString(path) {
		return ""
	}
	for _, ch := range path {
		if !unicode.IsPrint(ch) {
			return ""
		}
	}
	return path
}

// Pasting replaces the entire field. Only a separate key can confirm it.
func (r *loginDialog) importPathPaste(data []byte, overflow bool) {
	r.path, r.hint = "", importPathHint
	if !overflow && len(data) <= importPathLimit {
		if path := importFolder(string(data)); path != "" {
			r.path, r.hint = path, ""
		}
	}
}

func (r *loginDialog) importPathKey(key byte) {
	r.hint = ""
	switch key {
	case '\r', '\n':
		path := importFolder(r.path)
		if path == "" {
			r.hint = importPathHint
			return
		}
		if rest, ok := strings.CutPrefix(path, filepath.FromSlash("~/")); ok {
			home, err := os.UserHomeDir()
			if err != nil || !filepath.IsAbs(home) {
				r.hint = "Enter an absolute path to .gemini."
				return
			}
			path = filepath.Join(home, rest)
		}
		r.path, r.step = path, addHistoryChoice
	case 21:
		r.path = ""
	case 8, 127:
		_, n := utf8.DecodeLastRuneInString(r.path)
		r.path = r.path[:len(r.path)-n]
	default:
		if key >= ' ' && key <= '~' {
			if len(r.path) >= importPathLimit {
				r.hint = "Path too long. Ctrl+U clears the input."
				return
			}
			r.path += string(key)
		}
	}
}
