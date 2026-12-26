//go:build windows

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/providers/codex"
)

const (
	agyPowerShellBegin = "# >>> zai agy >>>"
	agyPowerShellEnd   = "# <<< zai agy <<<"
)

type windowsAGYShellStatus struct {
	Installed bool `json:"installed"`
	Changed   bool `json:"changed"`
}

var errShellUnsupported = errors.New("Codex shell integration requires Linux, WSL or macOS")

func setupShellOnStart(ctx context.Context, m *manager.Manager) string {
	if _, err := exec.LookPath("agy.exe"); err != nil {
		return ""
	}
	var state windowsAGYShellStatus
	_, err := m.ConfigureShellIntegration(ctx, "shell.agy.windows.enabled", true, true, func() error {
		var editErr error
		state, editErr = configureWindowsAGYShell(ctx, "enable")
		return editErr
	})
	if err != nil {
		return "AGY shell setup failed. Check zai status agy-shell."
	}
	if state.Changed {
		return "ZAI linked the native AGY frontend. Open a new PowerShell or CMD window."
	}
	return ""
}

func shellCommand(context.Context, string, []string, manager.Terminal) error {
	return errShellUnsupported
}

func bashLaunch(context.Context, []string, manager.Terminal) error { return errShellUnsupported }

func agyShellCommand(ctx context.Context, command string, args []string, terminal manager.Terminal) error {
	args, asJSON := splitJSON(args)
	if len(args) > 0 && args[0] == "agy-shell" {
		args = args[1:]
	}
	if len(args) != 0 {
		return errors.New("usage: zai enable|disable|status agy-shell [--json]")
	}
	var status windowsAGYShellStatus
	var err error
	if command == "status" {
		status, err = configureWindowsAGYShell(ctx, command)
		if err != nil {
			return err
		}
	} else {
		root, err := managerRoot()
		if err != nil {
			return err
		}
		m, err := manager.New(root, codex.Adapter{})
		if err != nil {
			return err
		}
		defer m.Close()
		_, err = m.ConfigureShellIntegration(ctx, "shell.agy.windows.enabled", false, command == "enable", func() error {
			var editErr error
			status, editErr = configureWindowsAGYShell(ctx, command)
			return editErr
		})
		if err != nil {
			return err
		}
	}
	if asJSON {
		return json.NewEncoder(terminal.Out).Encode(map[string]any{"agy_shell": status})
	}
	message := "AGY wrapper absent"
	if status.Installed {
		message = "AGY PowerShell and CMD wrappers installed"
	}
	if status.Changed {
		message += "\nOpen a new PowerShell or CMD window."
	}
	_, err = fmt.Fprintln(terminal.Out, message)
	return err
}

func configureWindowsAGYShell(ctx context.Context, action string) (windowsAGYShellStatus, error) {
	if action != "enable" && action != "disable" && action != "status" {
		return windowsAGYShellStatus{}, errors.New("invalid AGY shell action")
	}
	if err := ctx.Err(); err != nil {
		return windowsAGYShellStatus{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return windowsAGYShellStatus{}, errors.New("cannot determine the Windows user home")
	}
	root := filepath.Join(home, ".zai", "bin")
	shim := filepath.Join(root, "agy.cmd")
	manifest := filepath.Join(root, "agy-real-path")
	zaiManifest := filepath.Join(root, "zai-path")
	profiles := windowsPowerShellProfiles(home)
	if action == "status" {
		return windowsAGYShellStatus{Installed: windowsAGYInstalled(profiles, shim, manifest, zaiManifest)}, nil
	}
	if action == "disable" {
		changed := false
		for _, profile := range profiles {
			if removeWindowsAGYBlock(profile) {
				changed = true
			}
		}
		if _, err := os.Stat(shim); err == nil {
			if err := os.Remove(shim); err != nil {
				return windowsAGYShellStatus{}, err
			}
			changed = true
		}
		if _, err := os.Stat(manifest); err == nil {
			_ = os.Remove(manifest)
		}
		if _, err := os.Stat(zaiManifest); err == nil {
			_ = os.Remove(zaiManifest)
		}
		if err := removeWindowsUserPath(root); err != nil {
			return windowsAGYShellStatus{}, err
		}
		return windowsAGYShellStatus{Changed: changed}, nil
	}

	real, err := windowsRealAGY(shim, manifest)
	if err != nil {
		return windowsAGYShellStatus{}, err
	}
	zai, err := os.Executable()
	if err != nil || !filepath.IsAbs(zai) {
		return windowsAGYShellStatus{}, errors.New("cannot determine the ZAI executable path")
	}
	for _, profile := range profiles {
		if err := validateWindowsAGYBlock(profile, zai, real); err != nil {
			return windowsAGYShellStatus{}, err
		}
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return windowsAGYShellStatus{}, err
	}
	if err := os.WriteFile(manifest, []byte(real+"\n"), 0600); err != nil {
		return windowsAGYShellStatus{}, err
	}
	if err := os.WriteFile(zaiManifest, []byte(zai+"\n"), 0600); err != nil {
		_ = os.Remove(manifest)
		return windowsAGYShellStatus{}, err
	}
	if err := os.WriteFile(shim, []byte(windowsAGYCmd()), 0600); err != nil {
		_ = os.Remove(manifest)
		_ = os.Remove(zaiManifest)
		return windowsAGYShellStatus{}, err
	}
	for _, profile := range profiles {
		if err := installWindowsAGYBlock(profile, zai, real); err != nil {
			return windowsAGYShellStatus{}, err
		}
	}
	if err := addWindowsUserPath(root); err != nil {
		return windowsAGYShellStatus{}, err
	}
	return windowsAGYShellStatus{Installed: true, Changed: true}, nil
}

func windowsPowerShellProfiles(home string) []string {
	return []string{
		filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1"),
		filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1"),
	}
}

func windowsAGYInstalled(profiles []string, shim, manifest, zaiManifest string) bool {
	if _, err := os.Stat(shim); err != nil {
		return false
	}
	if _, err := os.Stat(manifest); err != nil {
		return false
	}
	if _, err := os.Stat(zaiManifest); err != nil {
		return false
	}
	for _, profile := range profiles {
		raw, err := os.ReadFile(profile)
		if err != nil || !strings.Contains(string(raw), agyPowerShellBegin) || !strings.Contains(string(raw), agyPowerShellEnd) {
			return false
		}
	}
	return true
}

func installWindowsAGYBlock(path, zai, real string) error {
	if err := validateWindowsAGYBlock(path, zai, real); err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		raw = nil
	} else if err != nil {
		return err
	}
	text := string(raw)
	if strings.Contains(text, agyPowerShellBegin) || strings.Contains(text, agyPowerShellEnd) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text+windowsAGYPowerShell(zai, real)), 0600)
}

func validateWindowsAGYBlock(path, zai, real string) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	text := string(raw)
	if strings.Contains(text, agyPowerShellBegin) || strings.Contains(text, agyPowerShellEnd) {
		if strings.Count(text, agyPowerShellBegin) != 1 || strings.Count(text, agyPowerShellEnd) != 1 || !strings.Contains(text, windowsAGYPowerShell(zai, real)) {
			return errors.New("edited or duplicate ZAI AGY markers in a PowerShell profile")
		}
		return nil
	}
	if strings.Contains(text, "function agy") || strings.Contains(text, "Set-Alias agy") || strings.Contains(text, "New-Alias agy") {
		return errors.New("another AGY PowerShell wrapper or alias exists")
	}
	return nil
}

func removeWindowsAGYBlock(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	text := string(raw)
	start := strings.Index(text, agyPowerShellBegin)
	end := strings.Index(text, agyPowerShellEnd)
	if start < 0 && end < 0 {
		return false
	}
	if start < 0 || end < start || strings.Count(text, agyPowerShellBegin) != 1 || strings.Count(text, agyPowerShellEnd) != 1 {
		return false
	}
	end += len(agyPowerShellEnd)
	if end < len(text) && text[end] == '\r' {
		end++
	}
	if end < len(text) && text[end] == '\n' {
		end++
	}
	if err := os.WriteFile(path, []byte(text[:start]+text[end:]), 0600); err != nil {
		return false
	}
	return true
}

func windowsAGYPowerShell(zai, real string) string {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	return "\n" + agyPowerShellBegin + "\n" +
		"$zaiAgyExecutable = " + quote(zai) + "\n" +
		"$realAgyExecutable = " + quote(real) + "\n" +
		"function agy {\n" +
		"    param([Parameter(ValueFromRemainingArguments = $true)][string[]]$Arguments)\n" +
		"    $first = if ($Arguments.Count -gt 0) { $Arguments[0] } else { '' }\n" +
		"    if ($first -in @('login','logout','models','usage','agent','agents','agentview','acp','changelog','conversations','help','install','mcp','plugin','plugins','remote-control','server','update','mic-serve','--help','-h','--version')) {\n" +
		"        & $realAgyExecutable @Arguments\n" +
		"    } else {\n" +
		"        & $zaiAgyExecutable _agy-native @Arguments\n" +
		"    }\n" +
		"    $global:LASTEXITCODE = $LASTEXITCODE\n" +
		"}\n" + agyPowerShellEnd + "\n"
}

func windowsAGYCmd() string {
	return "@echo off\r\n" +
		"setlocal\r\n" +
		"for /f \"usebackq delims=\" %%A in (\"%~dp0zai-path\") do set \"ZAI_AGY_ZAI=%%A\"\r\n" +
		"for /f \"usebackq delims=\" %%A in (\"%~dp0agy-real-path\") do set \"ZAI_AGY_REAL=%%A\"\r\n" +
		"if not defined ZAI_AGY_ZAI (echo ZAI could not find its executable 1>&2 & exit /b 1)\r\n" +
		"if not defined ZAI_AGY_REAL (echo ZAI could not find the native agy executable 1>&2 & exit /b 1)\r\n" +
		"if /I \"%~1\"==\"login\" goto native\r\n" +
		"if /I \"%~1\"==\"logout\" goto native\r\n" +
		"if /I \"%~1\"==\"models\" goto native\r\n" +
		"if /I \"%~1\"==\"usage\" goto native\r\n" +
		"if /I \"%~1\"==\"agent\" goto native\r\n" +
		"if /I \"%~1\"==\"agents\" goto native\r\n" +
		"if /I \"%~1\"==\"agentview\" goto native\r\n" +
		"if /I \"%~1\"==\"acp\" goto native\r\n" +
		"if /I \"%~1\"==\"changelog\" goto native\r\n" +
		"if /I \"%~1\"==\"conversations\" goto native\r\n" +
		"if /I \"%~1\"==\"help\" goto native\r\n" +
		"if /I \"%~1\"==\"install\" goto native\r\n" +
		"if /I \"%~1\"==\"mcp\" goto native\r\n" +
		"if /I \"%~1\"==\"plugin\" goto native\r\n" +
		"if /I \"%~1\"==\"plugins\" goto native\r\n" +
		"if /I \"%~1\"==\"remote-control\" goto native\r\n" +
		"if /I \"%~1\"==\"server\" goto native\r\n" +
		"if /I \"%~1\"==\"update\" goto native\r\n" +
		"if /I \"%~1\"==\"mic-serve\" goto native\r\n" +
		"if /I \"%~1\"==\"--help\" goto native\r\n" +
		"if /I \"%~1\"==\"-h\" goto native\r\n" +
		"if /I \"%~1\"==\"--version\" goto native\r\n" +
		"\"%ZAI_AGY_ZAI%\" _agy-native %*\r\n" +
		"set \"ZAI_AGY_EXIT=%ERRORLEVEL%\"\r\n" +
		"goto done\r\n" +
		":native\r\n\"%ZAI_AGY_REAL%\" %*\r\n" +
		"set \"ZAI_AGY_EXIT=%ERRORLEVEL%\"\r\n" +
		":done\r\nendlocal & exit /b %ZAI_AGY_EXIT%\r\n"
}

func windowsRealAGY(shim, manifest string) (string, error) {
	if raw, err := os.ReadFile(manifest); err == nil {
		if path := strings.TrimSpace(string(raw)); filepath.IsAbs(path) {
			return path, nil
		}
	}
	path, err := exec.LookPath("agy.exe")
	if err != nil {
		path, err = exec.LookPath("agy")
	}
	if err != nil || !filepath.IsAbs(path) || strings.EqualFold(path, shim) {
		return "", errors.New("cannot find the native agy.exe needed by the wrapper")
	}
	return path, nil
}

func windowsUserPath() (string, registry.Key, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return "", 0, err
	}
	path, _, err := key.GetStringValue("Path")
	if err != nil && err != registry.ErrNotExist {
		key.Close()
		return "", 0, err
	}
	return path, key, nil
}

func addWindowsUserPath(dir string) error {
	path, key, err := windowsUserPath()
	if err != nil {
		return err
	}
	defer key.Close()
	for _, item := range strings.Split(path, ";") {
		if strings.EqualFold(filepath.Clean(item), filepath.Clean(dir)) {
			return nil
		}
	}
	if path != "" && !strings.HasSuffix(path, ";") {
		path += ";"
	}
	return key.SetStringValue("Path", path+dir)
}

func removeWindowsUserPath(dir string) error {
	path, key, err := windowsUserPath()
	if err != nil {
		return err
	}
	defer key.Close()
	items := strings.Split(path, ";")
	kept := items[:0]
	for _, item := range items {
		if item != "" && !strings.EqualFold(filepath.Clean(item), filepath.Clean(dir)) {
			kept = append(kept, item)
		}
	}
	return key.SetStringValue("Path", strings.Join(kept, ";"))
}
