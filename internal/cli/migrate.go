package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/monitor"
	"zss.local/zai/internal/providers/codex/legacy"
	"zss.local/zai/internal/ui"
)

func (c codexCommands) importManager(ctx context.Context, args []string, out io.Writer) error {
	args, asJSON := splitJSON(args)
	usage := errors.New("usage: zai import codex --manager <root> [--policy] [--apply] [--json]")
	if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return usage
	}
	var apply, policy bool
	for _, arg := range args[1:] {
		switch {
		case arg == "--apply" && !apply:
			apply = true
		case arg == "--policy" && !policy:
			policy = true
		default:
			return usage
		}
	}
	root, err := managerRoot()
	if err != nil {
		return err
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return errors.New("manager migration requires Linux or macOS")
	}
	if err = separateCatalogs(args[0], root); err != nil {
		return err
	}
	open := manager.PreviewCatalog
	if apply {
		state, monitorErr := monitor.Status(root)
		running, relayErr := relayRunning(root)
		if monitorErr != nil || relayErr != nil || state.Status != "stopped" || running {
			return errors.New("verify the ZAI monitor and relay are stopped before importing")
		}
		open = manager.New
	}
	m, err := open(root, c.adapter)
	if err != nil {
		return err
	}
	defer m.Close()
	report, err := legacy.ImportManager(ctx, m, args[0], apply, policy)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(report)
	}
	if !apply {
		fmt.Fprintln(out, "Preview only. Stop the Python manager and both managers' services before using --apply.")
	}
	if report.SourceCredentialBackend == "keyring" {
		fmt.Fprintln(out, "The Python manager uses a keyring for its live login. This import uses its saved profile files.")
		if !apply {
			fmt.Fprintln(out, "To save a newer live login in the source profile, run codex-cli-manager --root <source-root> capture-active before importing.")
		}
	}
	for _, item := range report.Profiles {
		interval := time.Duration(item.RefreshIntervalSeconds) * time.Second
		fmt.Fprintf(out, "%s -> %s\t%s\tenabled=%t\tinterval=%s", item.Source, item.Name, item.Result, item.Enabled, ui.CheckInterval(interval))
		for _, family := range []string{"codex", "review"} {
			if until, ok := item.FamilyHolds[family]; ok {
				fmt.Fprintf(out, "\t%s hold until %s", family, usageTime(until))
			}
		}
		fmt.Fprintln(out)
	}
	if p := report.Policy; p != nil {
		fmt.Fprintf(out, "Policy %s, %s, 5h threshold %g%%, failure threshold %d, pools %s, quota switching %s\n", p.Mode, p.Strategy, p.Threshold, p.FailureThreshold, displayName(p.Pools), quotaState(*p))
		fmt.Fprintf(out, "Review 5h %g%%\tFamily fallback %s\n", p.AlternateThreshold, p.FamilyFallback)
		fmt.Fprintf(out, "Daemon policy %s\n", p.DaemonPolicy)
		if p.QuotaPaused && p.Mode == "auto" && (p.FailureThreshold > 0 || p.InvalidAuth) {
			fmt.Fprintln(out, "Configured health triggers can still switch profiles.")
		}
	}
	if apply {
		fmt.Fprintln(out, "Import complete. Check usage and select a profile before launching Codex.")
	}
	return nil
}

// Resolve the nearest existing parent before opening or creating a catalog.
// A misconfigured ZAI_HOME must never initialize SQLite in the Python tree.
func separateCatalogs(source, root string) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return errors.New("cannot open the Python manager directory")
	}
	parent, suffix := root, ""
	for {
		_, err = os.Lstat(parent)
		if !errors.Is(err, os.ErrNotExist) || parent == filepath.Dir(parent) {
			break
		}
		suffix = filepath.Join(filepath.Base(parent), suffix)
		parent = filepath.Dir(parent)
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	root = filepath.Join(parent, suffix)
	contains := func(a, b string) bool {
		part, err := filepath.Rel(a, b)
		return err == nil && (part == "." || filepath.IsLocal(part))
	}
	if contains(source, root) || contains(root, source) {
		return errors.New("use separate directories for ZAI and the Python manager")
	}
	for _, dir := range []string{filepath.Join(root, "profiles"), filepath.Join(root, "profiles", "codex")} {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil || !info.IsDir() {
			return errors.New("migration requires a local profile directory without symbolic links")
		}
	}
	return nil
}
