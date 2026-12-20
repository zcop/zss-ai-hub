package codex

import (
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

func (Adapter) InstallationIDPath(home string) string {
	return filepath.Join(home, "installation_id")
}

func (Adapter) ParseInstallationID(raw []byte) string {
	value := strings.TrimSpace(string(raw))
	if len(value) != 36 {
		return ""
	}
	parsed, err := uuid.Parse(value)
	if err != nil || parsed == uuid.Nil {
		return ""
	}
	return parsed.String()
}
