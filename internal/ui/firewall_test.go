package ui

import (
	"os/exec"
	"strings"
	"testing"
)

func TestFirewallScript(t *testing.T) {
	open := firewallScript(defaultRules())
	if strings.Contains(open, "DROP") {
		t.Fatal("all open but drops:\n" + open)
	}
	closed := firewallScript(fwRules{SSHFrom: "203.0.113.4", SSHPort: 2222})
	for _, want := range []string{
		"-A NODE-MAN -p tcp -m multiport --dports 80,443 -j DROP",
		"-A NODE-MAN -p tcp --dport 26656:26755 -j DROP",
		"iptables -t raw -A NODE-MAN -p tcp --dport 2222 ! -s 203.0.113.4 -j DROP",
		"ip6tables -t raw -A NODE-MAN -p tcp --dport 2222 -j DROP",
		"-I PREROUTING -i \"$iface\" -j NODE-MAN",
	} {
		if !strings.Contains(closed, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, never := range []string{"51820", "10250", "6443", "INPUT"} {
		if strings.Contains(closed, never) {
			t.Errorf("touches %s", never)
		}
	}
	for _, s := range []string{open, closed} {
		if out, err := exec.Command("sh", "-n", "-c", s).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
}
