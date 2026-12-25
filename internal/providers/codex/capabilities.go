package codex

import "zss.local/zai/internal/manager/provider"

// Check the optional interfaces here so a signature change can't silently
// disable an existing feature in the manager.
var (
	_ provider.Adapter           = Adapter{}
	_ provider.FileImporter      = Adapter{}
	_ provider.SignIn            = Adapter{}
	_ provider.APIKeySignIn      = Adapter{}
	_ provider.Launcher          = Adapter{}
	_ provider.StoreOpener       = Adapter{}
	_ provider.Identity          = Adapter{}
	_ provider.Installation      = Adapter{}
	_ provider.Usage             = Adapter{}
	_ provider.RoutedUsage       = Adapter{}
	_ provider.RoutedRefill      = Adapter{}
	_ provider.RefillEligibility = Adapter{}
	_ provider.QuotaFamilies     = Adapter{}
)

// These operations require a native ChatGPT login. API keys still support
// storing a profile and launching the client.
func (Adapter) SupportsRelayAuth(mode string) bool  { return mode == "chatgpt" }
func (Adapter) SupportsFamilyAuth(mode string) bool { return mode == "chatgpt" }
func (Adapter) SupportsRefillAuth(mode string) bool { return mode == "chatgpt" }
