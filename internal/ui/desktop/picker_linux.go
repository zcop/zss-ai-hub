//go:build linux && cgo

package desktop

import (
	"errors"
	"os/exec"
	"strings"
)

// pickImportPath uses a desktop file chooser when available. The selected
// path remains plain text in the form and is validated by the CLI.
func pickImportPath(_ uintptr, folder bool) (string, error) {
	var commands [][]string
	if folder {
		commands = [][]string{
			{"zenity", "--file-selection", "--directory", "--title=Select the saved profile folder"},
			{"kdialog", "--getexistingdirectory", ".", "--title", "Select the saved profile folder"},
			{"yad", "--file-selection", "--directory"},
		}
	} else {
		commands = [][]string{
			{"zenity", "--file-selection", "--title=Select the Codex auth.json file"},
			{"kdialog", "--getopenfilename", ".", "*.json", "--title", "Select the Codex auth.json file"},
			{"yad", "--file-selection"},
		}
	}
	for _, args := range commands {
		output, err := exec.Command(args[0], args[1:]...).Output()
		if err != nil {
			if errors.Is(err, exec.ErrNotFound) {
				continue
			}
			if len(output) == 0 {
				return "", nil
			}
			continue
		}
		return strings.TrimSpace(string(output)), nil
	}
	return "", errors.New("no native file picker is available; install zenity or kdialog")
}
