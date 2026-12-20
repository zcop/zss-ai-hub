package codex

import (
	"bytes"
	"crypto/rand"
	"encoding/json"

	"zss.local/zai/internal/relay/commands/syntax"
)

// RelayReply completes a local Responses turn. The marker survives Codex
// replay even when the client drops the original message ID.
func (Adapter) RelayReply(text string) []byte {
	id := rand.Text()
	type object = map[string]any
	item := object{
		"id": "msg_zai_" + id, "type": "message", "role": "assistant", "status": "completed",
		"content": []object{{"type": "output_text", "text": syntax.ReplyMarker + " " + text, "annotations": []string{}}},
	}
	response := object{"id": "resp_zai_" + id, "object": "response", "status": "in_progress"}
	var stream bytes.Buffer
	encoder := json.NewEncoder(&stream)
	event := func(data object) {
		stream.WriteString("data: ")
		_ = encoder.Encode(data)
		stream.WriteByte('\n')
	}
	event(object{"type": "response.created", "response": response})
	event(object{"type": "response.output_item.done", "output_index": 0, "item": item})
	response["status"] = "completed"
	response["output"] = []object{item}
	event(object{"type": "response.completed", "response": response})
	return stream.Bytes()
}
