package ui

import (
	"testing"
	"time"
)

// Tries while locked out must not extend the lock: once the oldest of the 5 wrong tries is 10
// minutes old, a right code gets through again.
func TestLockoutDoesNotExtend(t *testing.T) {
	a := &auth{fails: map[string][]time.Time{}, used: map[int64]bool{}}
	old := time.Now().Add(-9 * time.Minute)
	a.fails["ip"] = []time.Time{old, old, old, old, old}
	for range 3 {
		a.fail("ip") // retries during the lock
	}
	if n := len(a.fails["ip"]); n != 5 {
		t.Fatalf("tries during the lock counted: %d", n)
	}
	for i := range a.fails["ip"] {
		a.fails["ip"][i] = a.fails["ip"][i].Add(-2 * time.Minute) // 11 minutes ago now
	}
	if a.limited("ip") {
		t.Fatal("still locked after 10 minutes")
	}
}
