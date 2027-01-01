package failure

import "testing"

func TestParseDiagnosticIneligibleAccount(t *testing.T) {
	info := ParseDiagnostic("Error: Your current account is not eligible for Antigravity, because it is not currently available in your location.")
	if info.Health != "ineligible" {
		t.Fatalf("expected ineligible, got %+v", info)
	}
}
