package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"zss.local/zai/internal/diagnostics"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/codex"
)

type diagnosticCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type doctorReport struct {
	OK     bool                `json:"ok"`
	Checks []diagnosticCheck   `json:"checks"`
	Report *diagnostics.Report `json:"report,omitempty"`
}

func (report *doctorReport) add(name, status, message string) {
	if status == "error" {
		report.OK = false
	}
	report.Checks = append(report.Checks, diagnosticCheck{name, status, message})
}

// doctorCommand runs independent installation checks. Opening a Manager would create
// or migrate a catalog, so inspect the existing files using metadata only.
func doctorCommand(ctx context.Context, args []string, out io.Writer) error {
	args, jsonOutput := splitJSON(args)
	if len(args) > 1 || len(args) == 1 && args[0] != "--report" {
		return errors.New("usage: zai doctor [--report] [--json]")
	}
	report := doctorReport{OK: true}
	if len(args) == 1 {
		recent := diagnostics.Collect()
		report.Report = &recent
	}
	platform := runtime.GOOS + "/" + runtime.GOARCH
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		report.add("platform", "ok", platform)
	} else {
		report.add("platform", "warning", platform+" lacks monitor, re-login and local log support")
	}

	version, err := (codex.Adapter{}).Version(ctx)
	if err != nil {
		report.add("codex", "error", "cannot verify the Codex version, check the executable on PATH")
	} else {
		report.add("codex", "ok", "Codex "+version)
	}
	root, err := managerRoot()
	if err != nil || !managerDirectoryAccessible(root) {
		report.add("storage", "error", "check ZAI_HOME and directory permissions")
	} else {
		report.add("storage", "ok", "manager directory or its parent is accessible")
		report.checkCatalog(root)
		state, err := monitor.Status(root)
		switch {
		case err != nil:
			report.add("monitor", "warning", "monitor status unavailable")
		case state.LastError != "":
			report.add("monitor", "warning", "recent usage check failed")
		default:
			report.add("monitor", "ok", state.Status)
		}
	}
	report.checkProviderDependencies()
	report.checkDesktopDependency()
	if jsonOutput {
		if err := json.NewEncoder(out).Encode(report); err != nil {
			return err
		}
	} else {
		for _, c := range report.Checks {
			if _, err := fmt.Fprintf(out, "%-10s %-8s %s\n", c.Name, c.Status, c.Message); err != nil {
				return err
			}
		}
		if details := report.Report; details != nil {
			if _, err := fmt.Fprintf(out, "\nZAI %s on %s/%s, %d recent operations (local only)\n", details.Version, details.OS, details.Arch, len(details.Events)); err != nil {
				return err
			}
			for _, event := range details.Events {
				outcome := event.Outcome
				if event.Probes != nil {
					outcome = fmt.Sprintf("%s  stage=%s  probes=%d", outcome, event.Stage, *event.Probes)
				}
				if _, err := fmt.Fprintf(out, "%s  %s  %-8s %-10s %s\n", event.Time.Format(time.RFC3339), event.OperationID, event.Component, event.Command, outcome); err != nil {
					return err
				}
			}
		}
	}
	if !report.OK {
		return errors.New("required installation checks failed")
	}
	return nil
}

// checkProviderDependencies reports optional provider frontends without
// attempting a login, reading a credential file, or making a network request.
// Codex remains a required first-milestone dependency and is checked above by
// its isolated version probe. AGY is optional, so its absence is a warning.
func (report *doctorReport) checkProviderDependencies() {
	if _, err := exec.LookPath(agyExecutableName()); err != nil {
		report.add("agy", "warning", "AGY CLI not found on PATH; Antigravity features are unavailable")
		return
	}
	report.add("agy", "ok", "AGY CLI available")
}

// checkDesktopDependency verifies the sibling executable used by the native
// desktop launcher. It deliberately does not start the GUI or inspect user
// state, which keeps doctor safe on headless and remote systems.
func (report *doctorReport) checkDesktopDependency() {
	path := findDesktopExecutable()
	if path == "" {
		report.add("desktop", "warning", "zai-desktop is not installed beside the CLI")
		return
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		report.add("desktop", "error", "zai-desktop is not a regular executable file")
		return
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		report.add("desktop", "error", "zai-desktop is not executable")
		return
	}
	report.add("desktop", "ok", "native desktop binary available")
}

func agyExecutableName() string {
	if runtime.GOOS == "windows" {
		return "agy.exe"
	}
	return "agy"
}

func findDesktopExecutable() string {
	names := []string{"zai-desktop"}
	if runtime.GOOS == "windows" {
		names = []string{"zai-desktop.exe", "zai-desktop"}
	}
	// Prefer the executable next to the running CLI. This is the layout used
	// by every release archive and avoids selecting an unrelated GUI on PATH.
	if executable, err := os.Executable(); err == nil {
		for _, name := range names {
			candidate := filepath.Join(filepath.Dir(executable), name)
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	for _, name := range names {
		if candidate, err := exec.LookPath(name); err == nil {
			return candidate
		}
	}
	return ""
}

func managerDirectoryAccessible(path string) bool {
	for {
		info, err := os.Stat(path)
		if err == nil {
			return info.IsDir() && directoryAccess(path)
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, os.ErrNotExist) || parent == path {
			return false
		}
		path = parent
	}
}

func (report *doctorReport) checkCatalog(root string) {
	db, dbErr := os.Lstat(filepath.Join(root, "catalog.sqlite3"))
	key, keyErr := os.Lstat(filepath.Join(root, "catalog.key"))
	private := func(info os.FileInfo) bool {
		return info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0o077 == 0)
	}
	switch {
	case errors.Is(dbErr, os.ErrNotExist) && errors.Is(keyErr, os.ErrNotExist):
		report.add("catalog", "ok", "new installation, catalog not yet initialized")
	case dbErr != nil || keyErr != nil:
		report.add("catalog", "error", "catalog or original catalog key is missing or inaccessible")
	case !private(db) || !private(key):
		report.add("catalog", "error", "catalog and key must be private regular files")
	case key.Size() != 32 || db.Size() == 0:
		report.add("catalog", "error", "empty catalog or invalid catalog key size")
	case runtime.GOOS == "windows":
		report.add("catalog", "warning", "catalog and key present, verify Windows file permissions")
	default:
		report.add("catalog", "ok", "private catalog and key present")
	}
}
