package worker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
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
				return 0, nil, ErrWorkerStream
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
				Error        string  `json:"error"`
				Finished     string  `json:"finished_reason"`
				Turns        *int    `json:"num_turns"`
				Conversation string  `json:"conversation_id"`
				Response     *string `json:"response"`
			} `json:"result"`
		}
		if !utf8.Valid(line) || json.Unmarshal(line, &event) != nil {
			return Result{}, ErrWorkerProtocol
		}
		switch event.Event {
		case "":
			return Result{}, ErrWorkerProtocol
		case "error":
			return Result{}, ErrWorkerFailed
		case "init":
			if !nativeConversation(event.Conversation, expected) {
				return Result{}, ErrWorkerMismatch
			}
			expected = event.Conversation
		case "result":
			r := event.Result
			if extra || r == nil || r.Turns != nil && *r.Turns < 0 {
				return Result{}, ErrWorkerProtocol
			}
			if event.Conversation != "" && event.Conversation != r.Conversation {
				return Result{}, ErrWorkerMismatch
			}
			failed := r.Status == "ERROR" && (r.Finished == "" || r.Finished == "error")
			if !nativeConversation(r.Conversation, expected) {
				if failed && expected == "" && r.Conversation == "" && r.Turns != nil && *r.Turns == 0 {
					return Result{}, terminalFailure(r.Error, true)
				}
				return Result{}, ErrWorkerMismatch
			}
			if failed {
				return Result{}, terminalFailure(r.Error, false)
			}
			if r.Status != "SUCCESS" || r.Response == nil {
				return Result{}, ErrWorkerProtocol
			}
			return Result{Conversation: r.Conversation, Response: *r.Response}, nil
		}
	}
	return Result{}, ErrWorkerStream
}

// AGY can include a quota quote in an overload message, and both can
// produce identical stderr diagnostics. Inspect only the native terminal
// error's leading sentence. A match authorizes a usage check, never replay.
func quotaRejection(message string) bool {
	sentence, _, _ := strings.Cut(strings.TrimSpace(message), ".")
	switch sentence {
	case "You have exhausted your quota on this model", "Individual quota reached", "Third-party quota reached", "Weekly quota reached":
		return true
	}
	return false
}
