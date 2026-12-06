package ui

import "testing"

// RFC 6238 appendix B, SHA-1: secret "12345678901234567890", T = 59 s gives 94287082 (8 digits).
func TestTOTP(t *testing.T) {
	if got := totpAt("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", 59/30); got != "287082" {
		t.Fatalf("totp = %s, want 287082", got)
	}
}
