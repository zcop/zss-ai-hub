package codex

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"zss.local/zai/internal/relay/commands/syntax"
)

// RelayInput removes local turns from replayed Responses history. Only the
// final item of an ordinary user turn may dispatch a command. A local result
// with an empty command means the caller should display a usage notice.
func (Adapter) RelayInput(raw []byte, compact bool, headers http.Header) (clean []byte, command string, local bool, err error) {
	// The worker already validated the JSON. Avoid decoding large histories
	// without either marker. Escaped slashes or Unicode can hide a marker.
	if !mayContainLocal(raw) {
		return raw, "", false, nil
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || body == nil {
		return nil, "", false, errRelayRequest
	}
	input := body["input"]
	if !mayContainLocal(input) {
		return raw, "", false, nil
	}
	var items []json.RawMessage
	if input[0] == '"' {
		// The Responses shorthand is a single user message.
		items = []json.RawMessage{append(append([]byte(`{"role":"user","content":`), input...), '}')}
	} else if json.Unmarshal(input, &items) != nil {
		return nil, "", false, errRelayRequest
	}
	kept := items[:0]
	for index, item := range items {
		line, role := localMessage(item)
		if role == "" {
			kept = append(kept, item)
			continue
		}
		if !compact && index == len(items)-1 && role == "user" {
			local = true
			if mainRelayTurn(headers, body["client_metadata"]) {
				command = line
			}
		}
	}
	if len(kept) == len(items) {
		return raw, "", false, nil
	}
	body["input"], err = json.Marshal(kept)
	if err == nil {
		clean, err = json.Marshal(body)
	}
	if err != nil {
		return nil, "", false, errRelayRequest
	}
	return clean, command, local, nil
}

func mayContainLocal(raw []byte) bool {
	return bytes.Contains(raw, []byte(syntax.Prefix)) || bytes.Contains(raw, []byte(syntax.ReplyMarker)) ||
		bytes.Contains(raw, []byte(`\u`)) || bytes.Contains(raw, []byte(`\/`))
}

// Never interpret a tool result, system message or assistant text as input.
// A command mixed with attachments stays local but cannot execute.
func localMessage(raw []byte) (line, role string) {
	if !mayContainLocal(raw) {
		return "", ""
	}
	var msg struct {
		Type, Role string
		Content    json.RawMessage
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "" && msg.Type != "message" ||
		msg.Role != "user" && msg.Role != "assistant" || len(msg.Content) == 0 {
		return "", ""
	}
	var parts []json.RawMessage
	if msg.Content[0] == '"' {
		parts = []json.RawMessage{msg.Content}
	} else if json.Unmarshal(msg.Content, &parts) != nil {
		// A malformed single object may still hold private command text.
		parts = []json.RawMessage{msg.Content}
	}
	for _, part := range parts {
		if !mayContainLocal(part) {
			continue
		}
		var p struct{ Type, Text string }
		valid := false
		switch part[0] {
		case '"':
			valid = json.Unmarshal(part, &p.Text) == nil && msg.Content[0] == '"'
		case '{':
			valid = json.Unmarshal(part, &p) == nil && msg.Content[0] == '[' && p.Type == "input_text"
		}
		text := strings.TrimSpace(p.Text)
		if msg.Role == "assistant" {
			if strings.HasPrefix(text, syntax.ReplyMarker) {
				return "", "assistant"
			}
			continue
		}
		line, local := syntax.Match(text)
		if !local {
			continue
		}
		if !valid || len(parts) != 1 {
			return "", "user"
		}
		return line, "user"
	}
	return "", ""
}

// Codex can send auxiliary requests to /responses with a user command at
// the end of their replay. Check metadata in both supported locations.
func mainRelayTurn(headers http.Header, metadata json.RawMessage) bool {
	for key, values := range headers {
		switch strings.ToLower(key) {
		case "x-openai-subagent":
			return false
		case "x-codex-turn-metadata":
			if len(values) != 1 || !ordinaryTurn(values[0]) {
				return false
			}
		}
	}
	if len(metadata) == 0 {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(metadata, &fields) != nil || fields == nil {
		return false
	}
	for key, raw := range fields {
		switch strings.ToLower(key) {
		case "x-openai-subagent":
			return false
		case "x-codex-turn-metadata":
			var value string
			if json.Unmarshal(raw, &value) != nil || !ordinaryTurn(value) {
				return false
			}
		}
	}
	return true
}

func ordinaryTurn(value string) bool {
	var metadata map[string]json.RawMessage
	if json.Unmarshal([]byte(value), &metadata) != nil || metadata == nil {
		return false
	}
	kind, present := metadata["request_kind"]
	var name string
	return !present || json.Unmarshal(kind, &name) == nil && name == "turn"
}
