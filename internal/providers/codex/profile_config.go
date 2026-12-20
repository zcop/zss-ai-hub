package codex

// Forced login restrictions can cause Codex to sign out a mismatched grant.
// Refuse custom endpoints and provider overrides before activating a login or launching a helper.
func safeProfileConfig(config map[string]any, mode, workspace string) bool {
	forcedMode := "chatgpt"
	if mode == "apikey" {
		forcedMode = "api"
	}
	check := func(section map[string]any) bool {
		if forced, ok := section["forced_chatgpt_workspace_id"]; ok && (workspace == "" || forced != workspace) {
			return false
		}
		for key, expected := range map[string]string{
			"forced_login_method": forcedMode,
			"chatgpt_base_url":    "https://chatgpt.com/backend-api",
			"model_provider":      "openai",
		} {
			if value, ok := section[key]; ok && value != expected {
				return false
			}
		}
		providers, _ := section["model_providers"].(map[string]any)
		_, overridden := providers["openai"]
		return !overridden
	}
	if !check(config) {
		return false
	}
	if _, set := config["profile"]; set {
		active, ok := selectedConfig(config)
		return ok && check(active)
	}
	return true
}
