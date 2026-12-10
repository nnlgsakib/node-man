package ui

import "testing"

func TestAdminRe(t *testing.T) {
	out := "{\n \"chain_id\": \"nira_9988991-1\",\n \"admin\": \"0x949c956f4420cC21ec34A1cc29E56c4ddd1D6dA4\",\n \"operators\": []\n}"
	if m := adminRe.FindStringSubmatch(out); m == nil || m[1] != "0x949c956f4420cC21ec34A1cc29E56c4ddd1D6dA4" {
		t.Fatalf("got %v", m)
	}
	if adminRe.MatchString(`"admin": "0x12"`) {
		t.Fatal("short address matched")
	}
}
