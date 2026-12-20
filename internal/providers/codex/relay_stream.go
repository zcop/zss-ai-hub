package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"

	"zss.local/zai/internal/manager/provider"
)

// Keep at most one small SSE event for inspection. Large output items and
// tool results must keep flowing even if their terminating blank line is far
// away. Resume inspection at the next event, never in the middle of a line.
const maxRelayEvent = 64 << 10

// Return currently available line fragments so a lone CR can end an event
// immediately, even when the upstream keeps its connection open.
func splitRelayLine(data []byte, _ bool) (int, []byte, error) {
	if len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			i++
		}
		data = data[:i+1]
	}
	return len(data), data, nil
}

func (Adapter) RelayStream(dst io.Writer, src io.Reader) (health string, err error) {
	reader := bufio.NewScanner(src)
	reader.Buffer(make([]byte, 16<<10), 16<<10)
	reader.Split(splitRelayLine)
	var event []byte
	var continued, passthrough, previousCR bool
	for {
		more := reader.Scan()
		var line []byte
		end := false
		if more {
			line = reader.Bytes()
			// A split CRLF is one line break. If CR already flushed an
			// event, flush the trailing LF separately to preserve its bytes.
			end = !continued && (line[0] == '\r' ||
				line[0] == '\n' && (!previousCR || len(event) == 0 && !passthrough))
			previousCR = line[len(line)-1] == '\r'
			continued = !previousCR && line[len(line)-1] != '\n'
		}
		if !passthrough {
			event = append(event, line...)
			if !end && len(event) < maxRelayEvent && more {
				continue
			}
			passthrough = !end
			line = event
			if kind, code := streamFailure(event); kind != "" {
				// Failures are terminal. Do not forward raw error fields or
				// attempt to resume a turn that may already have run tools.
				health, line = safeStreamFailure(kind, code)
			}
			event = event[:0]
		}
		if len(line) > 0 {
			n, err := dst.Write(line)
			if err != nil {
				return health, err
			}
			if n != len(line) {
				return health, io.ErrShortWrite
			}
		}
		if health != "" || !more {
			return health, reader.Err()
		}
		if end {
			passthrough = false
		}
	}
}

// Event names may come from an SSE field or the Responses JSON envelope.
// Join data lines only for inspection. Always forward successful events in
// their original encoding, including comments, whitespace and line endings.
func streamFailure(event []byte) (kind, code string) {
	if !bytes.Contains(event, []byte("error")) && !bytes.Contains(event, []byte("failed")) &&
		!bytes.Contains(event, []byte(`\u`)) {
		return "", ""
	}
	var data []byte
	for line := range bytes.FieldsFuncSeq(event, func(r rune) bool { return r == '\r' || r == '\n' }) {
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			kind = string(value)
		case "data":
			data = append(data, value...)
			data = append(data, '\n')
		}
	}
	var payload struct {
		Type, Code string
		Error      relayFailure
		Response   struct{ Error relayFailure }
	}
	if err := json.Unmarshal(data, &payload); err != nil && len(event) >= maxRelayEvent {
		// A very large error message can truncate the inspection prefix.
		// Retain only complete machine fields preceding the large value.
		payload.Type, payload.Code = streamFailurePrefix(json.NewDecoder(bytes.NewReader(data)), 0)
	}
	if kind != "error" && kind != "response.failed" {
		kind = payload.Type
	}
	if kind != "error" && kind != "response.failed" {
		return "", ""
	}
	failures := [...]relayFailure{{Type: payload.Type, Code: payload.Code}, payload.Error, payload.Response.Error}
	for _, failure := range failures {
		if failure.transient() {
			return kind, "server_error"
		}
	}
	for _, failure := range failures {
		if failure.quota() {
			return kind, "usage_limit_reached"
		}
		for _, value := range []string{failure.Type, failure.Code} {
			switch value {
			case "quota_exhausted", "insufficient_quota":
				return kind, "usage_limit_reached"
			case "rate_limit_reached", "rate_limit_exceeded":
				return kind, "rate_limit_exceeded"
			}
		}
	}
	return kind, "server_error"
}

// Read only the envelope and its error objects. Never inspect arbitrary
// nested content (for example a tool's sample error or assistant output).
func streamFailurePrefix(dec *json.Decoder, depth int) (kind, code string) {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", ""
	}
	for dec.More() {
		field, err := dec.Token()
		if err != nil {
			break
		}
		switch {
		case field == "type":
			err = dec.Decode(&kind)
		case field == "code":
			err = dec.Decode(&code)
		case field == "response" && depth == 0, field == "error" && depth < 2:
			childType, childCode := streamFailurePrefix(dec, depth+1)
			if childCode != "" {
				code = childCode
			} else if field == "error" {
				code = childType
			}
		default:
			var skip json.RawMessage
			err = dec.Decode(&skip)
		}
		if err != nil {
			break
		}
	}
	_, _ = dec.Token()
	return kind, code
}

// Use only local values. An upstream code could trigger an automatic client
// retry, and other fields may contain a workspace ID, prompt or credentials.
func safeStreamFailure(kind, code string) (string, []byte) {
	health, message := "error", "The response failed. Check profile health in ZAI."
	switch code {
	case "usage_limit_reached":
		health, message = provider.RelayQuotaExhausted, "Quota exhausted. Check standby profiles with //zai list or wait for reset."
	case "rate_limit_exceeded":
		health, message = "rate_limited", "The workspace is rate limited. Wait before retrying."
	}
	type object = map[string]any
	event := object{"type": "error", "code": "relay_error", "message": message, "param": nil}
	if kind == "response.failed" {
		event = object{"type": kind, "response": object{
			"object": "response", "status": "failed", "output": []object{},
			"error": object{"code": "relay_error", "message": message},
		}}
	}
	data, _ := json.Marshal(event)
	return health, []byte("event: " + kind + "\ndata: " + string(data) + "\n\n")
}
