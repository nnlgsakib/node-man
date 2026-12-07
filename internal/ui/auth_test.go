package ui

import (
	"net/http/httptest"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1: secret "12345678901234567890", T = 59 s gives 94287082 (8 digits).
func TestTOTP(t *testing.T) {
	if got := totpAt("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", 59/30); got != "287082" {
		t.Fatalf("totp = %s, want 287082", got)
	}
}

func TestNoLogin(t *testing.T) {
	a := &auth{open: true, fails: map[string][]time.Time{}}
	r := httptest.NewRequest("GET", "/", nil)
	if !a.valid(r) || !a.recheck(r, "", "") {
		t.Fatal("test mode: every request is in, re-checks pass")
	}
	a.open = false
	if a.valid(r) || a.recheck(r, "x", "000000") {
		t.Fatal("normal mode: no session, no pass")
	}
}
