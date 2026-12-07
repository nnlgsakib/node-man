package supervisor

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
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

// Control endpoints need the control token, snapshots the snapshot token; a snapshot round-trips
// through tgz/untgz without the excluded file and node-man's own files.
func TestAuthAndSnapshot(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "data", "db"), 0o755)
	os.WriteFile(filepath.Join(home, "data", "db", "1.log"), []byte("blocks"), 0o644)
	os.WriteFile(filepath.Join(home, "data", "priv_validator_state.json"), []byte("{}"), 0o644)
	os.WriteFile(filepath.Join(home, holdName), nil, 0o644)
	s := &supervisor{cfg: Config{Home: home}}
	h := s.api("ctl", "snap")
	do := func(method, path, tok string) int {
		req := httptest.NewRequest(method, path, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for _, c := range []struct {
		method, path, tok string
		want              int
	}{
		{"POST", "/release", "", 401}, {"POST", "/release", "snap", 401}, {"GET", "/state", "x", 401},
		{"GET", "/snapshot", "ctl", 401}, {"GET", "/snapshot", "snap", 404}, // this node serves none
		{"POST", "/release", "ctl", 200},
	} {
		if got := do(c.method, c.path, c.tok); got != c.want {
			t.Errorf("%s %s with %q: %d, want %d", c.method, c.path, c.tok, got, c.want)
		}
	}
	if exists(filepath.Join(home, holdName)) {
		t.Fatal("release with the token did not release")
	}

	var b bytes.Buffer
	if err := tgz(&b, home, []string{"data"}, []string{"data/priv_validator_state.json"}); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := untgz(&b, dst); err != nil {
		t.Fatal(err)
	}
	if bz, _ := os.ReadFile(filepath.Join(dst, "data", "db", "1.log")); string(bz) != "blocks" {
		t.Fatal("data not copied")
	}
	if exists(filepath.Join(dst, "data", "priv_validator_state.json")) {
		t.Fatal("excluded file copied")
	}
}

// An imported key replaces the init's own; the init's other files stay.
func TestHomeKeysOverInit(t *testing.T) {
	home := t.TempDir()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "config/key.json", Mode: 0o600, Size: 8, Typeflag: tar.TypeReg})
	tw.Write([]byte("imported"))
	tw.Close()
	gz.Close()
	KeysFile = filepath.Join(t.TempDir(), "home.tgz")
	if err := os.WriteFile(KeysFile, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &supervisor{cfg: Config{Home: home, Init: []string{"sh", "-c", "mkdir -p {{.Home}}/config && echo init > {{.Home}}/config/key.json && echo init > {{.Home}}/config/config.toml"}}}
	if err := s.makeHome(); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{"config/key.json": "imported", "config/config.toml": "init\n"} {
		if b, _ := os.ReadFile(filepath.Join(home, f)); string(b) != want {
			t.Fatalf("%s: %q, want %q", f, b, want)
		}
	}
}

func TestBootstrapChecksum(t *testing.T) {
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "data"), 0o755)
	os.WriteFile(filepath.Join(src, "data", "x"), []byte("blocks"), 0o644)
	var b bytes.Buffer
	if err := tgz(&b, src, []string{"data"}, nil); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(b.Bytes()) }))
	defer srv.Close()
	sum := sha256.Sum256(b.Bytes())
	for _, c := range []struct {
		sum string
		ok  bool
	}{{hex.EncodeToString(sum[:]), true}, {strings.Repeat("0", 64), false}, {"", true}} {
		s := &supervisor{cfg: Config{Home: t.TempDir(), Bootstrap: srv.URL, BootstrapSHA256: c.sum}}
		if err := s.bootstrap(); (err == nil) != c.ok {
			t.Errorf("sha256 %q: %v", c.sum, err)
		}
	}
}

func TestDirSize(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(d, "x"), make([]byte, 10), 0o644)
	os.WriteFile(filepath.Join(d, "a", "b", "y"), make([]byte, 32), 0o644)
	if n := dirSize(d); n != 42 {
		t.Fatalf("dirSize = %d, want 42", n)
	}
}
