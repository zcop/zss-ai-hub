//go:build darwin && cgo

package desktop

import (
	"errors"
	"os/exec"
	"strings"
)

// pickImportPath uses macOS's native file chooser. The selected path remains
// plain text in the form and is validated by the CLI.
func pickImportPath(_ uintptr, folder bool) (string, error) {
	prompt := "Select the Codex auth.json file"
	choice := "choose file with prompt " + appleScriptQuote(prompt)
	if folder {
		prompt = "Select the saved profile folder"
		choice = "choose folder with prompt " + appleScriptQuote(prompt)
	}
	output, err := exec.Command("/usr/bin/osascript", "-e", "POSIX path of ("+choice+")").CombinedOutput()
	if err != nil {
		// osascript reports a user cancellation as a non-zero exit. Leave the
		// form unchanged in that case.
		if strings.Contains(string(output), "User canceled") || strings.Contains(string(output), "User cancelled") {
			return "", nil
		}
		return "", errors.New("could not open the macOS file picker")
	}
	return strings.TrimSpace(string(output)), nil
}

func appleScriptQuote(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `\\"`) + `"`
}
