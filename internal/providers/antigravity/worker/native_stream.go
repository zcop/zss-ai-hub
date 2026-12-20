package worker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"

	"github.com/google/uuid"
)

func nativeConversation(id, expected string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id && (expected == "" || id == expected)
}

// Only the conversation ID and successful final answer may leave the
// adapter. In particular ignore thinking, tool details and raw errors.
func nativeResult(stdout io.Reader, expected string) (Result, error) {
	scanner := bufio.NewScanner(io.LimitReader(stdout, 64<<20))
	scanner.Buffer(nil, 16<<20)
	var extra bool
	scanner.Split(func(data []byte, eof bool) (int, []byte, error) {
		n, token, err := bufio.ScanLines(data, eof)
		if n != 0 {
			if data[n-1] != '\n' {
				return 0, nil, ErrWorkerFailed
			}
			extra = len(bytes.TrimSpace(data[n:])) != 0
		}
		return n, token, err
	})
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var event struct {
			Event        string `json:"event"`
			Conversation string `json:"conversation_id"`
			Result       *struct {
				Status       string  `json:"status"`
				Conversation string  `json:"conversation_id"`
				Response     *string `json:"response"`
			} `json:"result"`
		}
		if !utf8.Valid(line) || json.Unmarshal(line, &event) != nil {
			return Result{}, ErrWorkerFailed
		}
		switch event.Event {
		case "", "error":
			return Result{}, ErrWorkerFailed
		case "init":
			if !nativeConversation(event.Conversation, expected) {
				return Result{}, ErrWorkerFailed
			}
			expected = event.Conversation
		case "result":
			r := event.Result
			if extra || r == nil || r.Status != "SUCCESS" || r.Response == nil || !nativeConversation(r.Conversation, expected) {
				return Result{}, ErrWorkerFailed
			}
			return Result{Conversation: r.Conversation, Response: *r.Response}, nil
		}
	}
	return Result{}, ErrWorkerFailed
}
