// Package syntax identifies local command text in provider-specific messages.
// It has no dependency on a relay transport or on the account manager.
package syntax

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const Prefix = "//zai"
const ReplyMarker = "[zai local]"

// Match distinguishes ordinary prose from a local request. Malformed commands
// remain local with an empty line so no part of them reaches the model.
func Match(text string) (line string, local bool) {
	text = strings.TrimSpace(text)
	rest, ok := strings.CutPrefix(text, Prefix)
	first, _ := utf8.DecodeRuneInString(rest)
	if !ok || rest != "" && !unicode.IsSpace(first) {
		return "", false
	}
	if len(text) > 512 || strings.IndexFunc(text, invalidRune) >= 0 {
		return "", true
	}
	return text, true
}

func invalidRune(r rune) bool {
	return r != '\t' && !unicode.IsPrint(r)
}
