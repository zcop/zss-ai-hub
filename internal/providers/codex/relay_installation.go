package codex

import (
	"encoding/json"
	"net/http"
	"strings"
)

// The Codex client sends its installation ID as a client metadata field and
// inside a JSON string containing turn metadata. Limit rewriting to these
// protocol fields so the prompt and the working directory stay intact.
func rewriteInstallationMetadata(body map[string]json.RawMessage, installationID string) error {
	id, _ := json.Marshal(installationID)
	for key, raw := range body {
		if !strings.EqualFold(key, "client_metadata") {
			continue
		}
		var metadata map[string]json.RawMessage
		if json.Unmarshal(raw, &metadata) != nil {
			return errRelayRequest
		}
		for name, field := range metadata {
			switch {
			case strings.EqualFold(name, "x-codex-installation-id"):
				metadata[name] = id
			case strings.EqualFold(name, "x-codex-turn-metadata"):
				var turn string
				if json.Unmarshal(field, &turn) != nil {
					return errRelayRequest
				}
				value, err := rewriteInstallationTurn(turn, installationID)
				if err != nil {
					return err
				}
				metadata[name], _ = json.Marshal(value)
			}
		}
		body[key], _ = json.Marshal(metadata)
	}
	return nil
}

func rewriteInstallationTurn(turn, installationID string) (string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(turn), &fields) != nil || fields == nil {
		return "", errRelayRequest
	}
	for key := range fields {
		if strings.EqualFold(key, "installation_id") {
			fields[key], _ = json.Marshal(installationID)
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return "", errRelayRequest
	}
	return string(raw), nil
}

func copyInstallationTurnHeader(dst, src http.Header, installationID string) error {
	const header = "X-Codex-Turn-Metadata"
	for key, values := range src {
		if !strings.EqualFold(key, header) {
			continue
		}
		if len(values) != 1 || dst.Get(header) != "" {
			return errRelayRequest
		}
		value, err := rewriteInstallationTurn(values[0], installationID)
		if err != nil {
			return err
		}
		dst.Set(header, value)
	}
	return nil
}
