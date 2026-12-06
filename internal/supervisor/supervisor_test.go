package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Settings are merged into the existing file (templated), other keys kept; peers exclude this node.
func TestFilesAndPeers(t *testing.T) {
	home := t.TempDir()
	p := filepath.Join(home, "config.toml")
	os.WriteFile(p, []byte("moniker = \"a\"\n[rpc]\nladdr = \"tcp://127.0.0.1:1\"\ncors = []\n"), 0o644)
	s := &supervisor{cfg: Config{Name: "n1", Home: home, Vars: map[string]string{"x": "5s"},
		Files: []v1.File{{Path: "config.toml", TOML: "[rpc]\nladdr = \"tcp://0.0.0.0:1\"\n[consensus]\ntimeout_commit = \"{{.Vars.x}}\"\n"}}}}
	if err := s.applyFiles(); err != nil {
		t.Fatal(err)
	}
	bz, _ := os.ReadFile(p)
	for _, want := range []string{`moniker = 'a'`, `laddr = 'tcp://0.0.0.0:1'`, `timeout_commit = '5s'`, `cors = []`} {
		if !strings.Contains(string(bz), want) {
			t.Errorf("missing %s in\n%s", want, bz)
		}
	}
	if s.peers() != "" {
		t.Fatal("peers without a peers config")
	}
	s.cfg.Peers = &v1.Peers{}
	dir := t.TempDir()
	pf := filepath.Join(dir, "peers")
	os.WriteFile(pf, []byte("n0\ta@n0:1\nn1\tb@n1:1\nn2\tc@n2:1"), 0o644)
	if got := peersFrom(pf, "n1", ","); got != "a@n0:1,c@n2:1" {
		t.Fatalf("peers %q", got)
	}
}
