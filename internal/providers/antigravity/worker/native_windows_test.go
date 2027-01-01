package worker

import (
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestPrepareForcesFileTokenStorage(t *testing.T) {
	home := t.TempDir()
	temp := filepath.Join(home, ".tmp")
	cmd := exec.Command("cmd.exe")
	prepare(cmd, home, temp)

	for _, want := range []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		"APPDATA=" + filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local"),
		"TEMP=" + temp,
		"TMP=" + temp,
		"TMPDIR=" + temp,
	} {
		if !slices.Contains(cmd.Env, want) {
			t.Errorf("prepare env missing %q: %v", want, cmd.Env)
		}
	}
}
