package ui

import (
	"os/exec"
	"strings"
	"testing"
)

// The install script parses as shell; the firewall part only when asked, with the SSH port kept
// open and the kubelet open to the control plane only.
func TestInstallScript(t *testing.T) {
	off := installScript("https://203.0.113.1:6443", "tok", "v1.37.3+k3s1", "vps2", "198.51.100.2", 2222, false)
	on := installScript("https://203.0.113.1:6443", "tok", "v1.37.3+k3s1", "vps2", "198.51.100.2", 2222, true)
	for _, s := range []string{off, on} {
		if out, err := exec.Command("sh", "-n", "-c", s).CombinedOutput(); err != nil {
			t.Fatalf("shell syntax: %v %s\n%s", err, out, s)
		}
		if !strings.Contains(s, "timedatectl set-ntp true") || !strings.Contains(s, `--node-external-ip "198.51.100.2"`) || !strings.Contains(s, `INSTALL_K3S_VERSION="v1.37.3+k3s1"`) {
			t.Fatalf("missing time sync or join:\n%s", s)
		}
	}
	if strings.Contains(off, "ufw") {
		t.Fatal("ufw without firewall")
	}
	for _, want := range []string{"ufw allow 2222/tcp", `getent ahostsv4 "203.0.113.1"`, `ufw allow from "$cp" to any port 10250`, "ufw --force enable"} {
		if !strings.Contains(on, want) {
			t.Fatalf("missing %q:\n%s", want, on)
		}
	}
	if strings.Index(on, "ufw allow 2222/tcp") > strings.Index(on, "ufw --force enable") {
		t.Fatal("ufw enabled before SSH is allowed")
	}
}
