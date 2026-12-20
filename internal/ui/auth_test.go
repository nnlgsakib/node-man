package ui

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
)

// RFC 6238 appendix B, SHA-1: secret "12345678901234567890", T = 59 s gives 94287082 (8 digits).
func TestTOTP(t *testing.T) {
	if got := totpAt("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", 59/30); got != "287082" {
		t.Fatalf("totp = %s, want 287082", got)
	}
}

func TestNoLogin(t *testing.T) {
	a := &auth{open: true, fails: map[string][]time.Time{}, used: map[int64]bool{}}
	r := httptest.NewRequest("GET", "/", nil)
	if !a.valid(r) || !a.recheck(httptest.NewRecorder(), r, "", "") {
		t.Fatal("test mode: every request is in, re-checks pass")
	}
	a.open = false
	if a.valid(r) || a.recheck(httptest.NewRecorder(), r, "x", "000000") {
		t.Fatal("normal mode: no session, no pass")
	}
}

const testTOTP = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func testAuth(t *testing.T) *auth {
	h, _ := bcrypt.GenerateFromPassword([]byte("right password"), bcrypt.MinCost)
	return &auth{fails: map[string][]time.Time{}, used: map[int64]bool{},
		sec: corev1.Secret{Data: map[string][]byte{"password": h, "totp": []byte(testTOTP), "session": []byte("k")}}}
}

func code(d int64) string { return totpAt(testTOTP, time.Now().Unix()/30+d) }

// The cases that said "wrong password or code" before, each with its own answer now. On a fake
// clock: wrong tries wait, and a code's 30 seconds must not end in between.
func TestVerify(t *testing.T) { synctest.Test(t, testVerify) }

func testVerify(t *testing.T) {
	a := testAuth(t)
	if why := a.verify("ip", "nope", code(0)); !strings.HasPrefix(why, "wrong password") {
		t.Fatalf("wrong password: %q", why)
	}
	if why := a.verify("ip", "right password", code(1)); why != "" { // phone a little ahead: in
		t.Fatalf("a step ahead refused: %q", why)
	}
	if why := a.verify("ip", "right password", code(0)); why != "" { // the step before: still good
		t.Fatalf("an earlier unused code refused: %q", why)
	}
	if why := a.verify("ip", "right password", code(0)); !strings.Contains(why, "used already") {
		t.Fatalf("reuse: %q", why)
	}
	if why := a.verify("ip", "right password", code(-6)); !strings.Contains(why, "disagree on the time by about 180 seconds") {
		t.Fatalf("clock off: %q", why)
	}
	if why := a.verify("ip", "right password", "123456"); !strings.HasPrefix(why, "wrong code") || !strings.Contains(why, "3 more wrong tries") {
		t.Fatalf("wrong code: %q", why) // 2 wrong so far (reuse and clocks do not count): 3 left
	}
	for range 3 {
		a.verify("ip", "nope", "")
	}
	if why := a.verify("ip", "right password", code(-1)); !strings.HasPrefix(why, "5 wrong tries: locked") {
		t.Fatalf("locked: %q", why)
	}
	if why := a.verify("other", "right password", code(-1)); why != "" {
		t.Fatalf("another address is not locked: %q", why)
	}
}

// A login gives 30 days and freshFor without re-checks; an older proof asks again.
func TestSessionFresh(t *testing.T) {
	a := testAuth(t)
	w := httptest.NewRecorder()
	a.cookie(w)
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(w.Result().Cookies()[0])
	if !a.valid(r) || a.fresh(r) < freshFor-time.Minute || !a.recheck(httptest.NewRecorder(), r, "", "") {
		t.Fatal("just logged in: valid and fresh")
	}
	if c := w.Result().Cookies()[0]; c.MaxAge != 30*24*3600 {
		t.Fatalf("session %d s", c.MaxAge)
	}
	old := time.Now().Add(-time.Hour).Unix()
	v := strings.Join([]string{itoa(time.Now().Add(time.Hour).Unix()), itoa(old)}, ".")
	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Cookie", cookieName+"="+v+"."+a.sign(v))
	if !a.valid(r) || a.fresh(r) != 0 || a.recheck(httptest.NewRecorder(), r, "", "") {
		t.Fatal("an hour after: still in, but sensitive actions ask again")
	}
	r.Header.Set("Cookie", cookieName+"="+v+".bad")
	if a.valid(r) {
		t.Fatal("a bad signature is in")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestClientIP(t *testing.T) {
	for xff, want := range map[string]string{
		"":                       "192.0.2.9", // RemoteAddr
		"203.0.113.5":            "203.0.113.5",
		"203.0.113.5, 10.42.0.7": "203.0.113.5", // through cloudflared: its pod address skipped
		"1.1.1.1, 203.0.113.5":   "203.0.113.5", // the rightmost outside address
		"10.42.0.3":              "10.42.0.3",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "192.0.2.9:1234"
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		if got := clientIP(r); got != want {
			t.Errorf("%q: %s, want %s", xff, got, want)
		}
	}
}
