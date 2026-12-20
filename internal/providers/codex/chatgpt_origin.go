package codex

import "encoding/json"

const (
	defaultChatGPTOrigin = "https://chatgpt.com"
	govChatGPTOrigin     = "https://gov.chatgpt.com"
)

func chatGPTOrigin(raw []byte) string {
	var login activeLogin
	if json.Unmarshal(raw, &login) == nil &&
		(decodeClaims(login.Tokens.Access).Auth.FedRAMP || decodeClaims(login.Tokens.ID).Auth.FedRAMP) {
		return govChatGPTOrigin
	}
	return defaultChatGPTOrigin
}
