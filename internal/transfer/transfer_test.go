package transfer

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, dir, name, text string, age time.Duration) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Passes while the node writes, then the final one: everything arrives, also a file that changed
// right after it was read with the same size and time stamp (a validator's signing state must
// never be an older one), and what the node removed is gone.
func TestTransfer(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	put(t, src, "data/000001.sst", strings.Repeat("a", 100000), time.Hour)
	put(t, src, "data/000002.sst", "old table", time.Hour)
	put(t, src, "data/state.json", `{"height":"100"}`, 0)
	put(t, src, "config/node_key.json", "key", time.Hour)
	put(t, src, ".node-man-init", "", time.Hour)
	os.Symlink("000001.sst", filepath.Join(src, "data/CURRENT"))
	srv := httptest.NewServer(Handler(src, "tok"))
	defer srv.Close()

	if err := pull(srv.URL, "wrong", dst, 1, false); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("wrong token: %v", err)
	}
	if err := pull(srv.URL, "tok", dst, 1, false); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(filepath.Join(src, "data/state.json"))
	if err := os.WriteFile(filepath.Join(src, "data/state.json"), []byte(`{"height":"101"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(filepath.Join(src, "data/state.json"), fi.ModTime(), fi.ModTime()) // same size, same time
	os.Remove(filepath.Join(src, "data/000002.sst"))
	put(t, src, "data/000003.sst", "new table", 0)
	put(t, dst, "data/left-over", "from a pass cut off", 0)

	if err := pull(srv.URL, "tok", dst, 1, true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dst, "data/state.json"); got != `{"height":"101"}` {
		t.Fatalf("signing state: %s", got)
	}
	if read(t, dst, "data/CURRENT") != strings.Repeat("a", 100000) || read(t, dst, "config/node_key.json") != "key" {
		t.Fatal("files differ")
	}
	a, _ := os.OpenRoot(src)
	b, _ := os.OpenRoot(dst)
	la, _ := list(a)
	lb, _ := list(b)
	if !maps.Equal(la, lb) {
		t.Fatalf("lists differ:\n%v\n%v", la, lb)
	}
	// nothing changed: nothing is sent
	if c := changed(la, lb); len(c) != 0 {
		t.Fatalf("sent again: %v", c)
	}
}

// A stream that breaks is an error, and the half-written file is not taken for a good one.
func TestBroken(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	put(t, src, "big", strings.Repeat("x", 5<<20), time.Hour)
	put(t, dst, "big", strings.Repeat("x", 1<<20), 0)
	cut := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		Handler(src, "tok").ServeHTTP(rec, r)
		b := rec.Body.Bytes()
		if cut {
			w.Write(b[:len(b)/2])
			panic(http.ErrAbortHandler)
		}
		w.Write(b)
	}))
	defer srv.Close()
	if err := pull(srv.URL, "tok", dst, 1, true); err == nil {
		t.Fatal("half a stream, no error")
	}
	cut = false
	if err := pull(srv.URL, "tok", dst, 1, true); err != nil || read(t, dst, "big") != strings.Repeat("x", 5<<20) {
		t.Fatalf("the next pass must repair it: %v", err)
	}
}
