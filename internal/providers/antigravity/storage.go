package antigravity

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"zss.local/zai/internal/manager/provider"
)

const (
	cliDir        = "antigravity-cli"
	legacyToken   = "antigravity-oauth-token"
	unifiedToken  = legacyToken + "-unified"
	sessionMarker = unifiedToken + "-session"
	maxFileSize   = 1 << 20
)

var (
	errDirectory = errors.New("expected a safe Antigravity profile directory without symbolic links")
	errFile      = errors.New("expected a private regular Antigravity credential file up to 1 MiB")
	errLayout    = errors.New("expected one Antigravity login, either legacy or unified with an optional empty session marker")
)

// The catalog stores the actual selected path. Changing credential formats
// in a registered home requires an explicit import of the new login.
func (Adapter) CredentialPath(home string) string {
	dir := filepath.Join(home, ".gemini", cliDir)
	path := filepath.Join(dir, unifiedToken)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return filepath.Join(dir, legacyToken)
	}
	return path
}

func safeDirectory(dir string, private bool) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(dir) || resolved != filepath.Clean(dir) && !(runtime.GOOS == "windows" && strings.EqualFold(resolved, filepath.Clean(dir))) {
		return false
	}
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() && safeMode(info, private)
}

// A missing optional file returns nil. Empty files are distinct from missing
// ones because unified sign-in can include a zero-byte session marker.
func readOptional(root *os.Root, name string, private bool) ([]byte, error) {
	before, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !before.Mode().IsRegular() || before.Size() > maxFileSize ||
		!safeMode(before, private) {
		return nil, errFile
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, errFile
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, errFile
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxFileSize+1))
	if err != nil || len(raw) > maxFileSize {
		return nil, errFile
	}
	return raw, nil
}

type savedLogin struct {
	name   string
	raw    []byte
	marker bool
}

// Read only the known login files. Never fall back to a second credential or
// attempt a desktop Secret Service lookup if any part of the set is invalid.
func loadLogin(gemini string, managed bool) (savedLogin, error) {
	dir := filepath.Join(gemini, cliDir)
	if filepath.Base(gemini) != ".gemini" || !safeDirectory(gemini, managed) || !safeDirectory(dir, managed) {
		return savedLogin{}, errDirectory
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return savedLogin{}, errDirectory
	}
	defer root.Close()
	legacy, err := readOptional(root, legacyToken, true)
	if err != nil {
		return savedLogin{}, err
	}
	unified, err := readOptional(root, unifiedToken, true)
	if err != nil {
		return savedLogin{}, err
	}
	marker, err := readOptional(root, sessionMarker, false)
	if err != nil {
		return savedLogin{}, err
	}
	if (legacy == nil) == (unified == nil) || len(marker) != 0 || marker != nil && unified == nil {
		return savedLogin{}, errLayout
	}
	saved := savedLogin{name: legacyToken, raw: legacy}
	if unified != nil {
		saved = savedLogin{name: unifiedToken, raw: unified, marker: marker != nil}
	}
	doc, err := parseLogin(saved.raw)
	if err != nil || doc.Unified != (unified != nil) {
		return savedLogin{}, provider.ErrInvalidCredentials
	}
	if _, err := doc.info(); err != nil {
		return savedLogin{}, err
	}
	return saved, nil
}

func (Adapter) CheckStorage(home string) error {
	if !safeDirectory(home, true) {
		return errDirectory
	}
	_, err := loadLogin(filepath.Join(home, ".gemini"), true)
	return err
}

func safeMode(info os.FileInfo, private bool) bool {
	// Windows uses an inheritable DACL on each staged worker home.
	return runtime.GOOS == "windows" || info.Mode().Perm()&0022 == 0 && (!private || info.Mode().Perm()&0077 == 0)
}
