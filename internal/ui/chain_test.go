package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// An imported validator's files become a home.tgz the supervisor unpacks over the node's init.
func TestImportTgz(t *testing.T) {
	k, err := loadKind("nira")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for name, path := range k.Net.Import {
		if strings.HasPrefix(path, "/") || strings.Contains(path, "..") {
			t.Fatalf("import %s: %s must stay inside the home", name, path)
		}
		files[path] = []byte(`{"name":"` + name + `"}`)
	}
	b, err := tgz(files)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(tr)
		if !bytes.Equal(got, files[h.Name]) || h.Mode != 0o600 {
			t.Fatalf("%s: %q mode %o", h.Name, got, h.Mode)
		}
		names = append(names, h.Name)
	}
	want := "config/duty_key.json config/node_key.json config/priv_validator_key.json data/priv_validator_state.json"
	if strings.Join(names, " ") != want {
		t.Fatalf("files %v, want %s", names, want)
	}
}

// A bootstrap node's address: the node is told its public IP; other operators get id@ip:port.
func TestPublicP2P(t *testing.T) {
	k, _ := loadKind("nira")
	pp := k.Net.PublicP2P
	arg, err := render(pp.Args[0], map[string]any{"IP": "203.0.113.7", "Port": 26656})
	if err != nil || arg != "--p2p.external-address=203.0.113.7:26656" {
		t.Fatalf("arg %q %v", arg, err)
	}
	peer, err := render(pp.Peer, map[string]any{"ID": "abc123", "IP": "203.0.113.7", "Port": 26657})
	if err != nil || peer != "abc123@203.0.113.7:26657" {
		t.Fatalf("peer %q %v", peer, err)
	}
	if len(k.Net.Domain.Endpoints) != 4 {
		t.Fatalf("domain endpoints %v", k.Net.Domain.Endpoints)
	}
}

// Key export: refused without the password and a code; with them, only key Secrets go out.
func TestExportKeys(t *testing.T) {
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	v1.AddToScheme(sch)
	sec := func(name string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "net"}, Data: map[string][]byte{"k": []byte(name)}}
	}
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(
		&v1.Chain{ObjectMeta: metav1.ObjectMeta{Name: "net", Namespace: "net"}},
		sec("network-keys"), sec("val0-keys"), sec("val0-node-man-auth")).Build()
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	totp := "JBSWY3DPEHPK3PXP"
	s := &Server{c: c, a: &auth{sec: corev1.Secret{Data: map[string][]byte{"password": hash, "totp": []byte(totp)}}, fails: map[string][]time.Time{}, used: map[int64]bool{}}}
	call := func(pw, code string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/networks/net/keys", strings.NewReader(`{"Password":"`+pw+`","Code":"`+code+`"}`))
		r.SetPathValue("ns", "net")
		w := httptest.NewRecorder()
		s.exportKeys(w, r)
		return w
	}
	code := totpAt(totp, time.Now().Unix()/30)
	if w := call("bad", code); w.Code != 403 {
		t.Fatalf("wrong password: %d", w.Code)
	}
	w := call("pw", code)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	gz, _ := gzip.NewReader(w.Body)
	tr := tar.NewReader(gz)
	var names []string
	for h, err := tr.Next(); err == nil; h, err = tr.Next() {
		names = append(names, h.Name)
	}
	if strings.Join(names, " ") != "network-keys/k val0-keys/k" {
		t.Fatalf("exported %v", names)
	}
}

// A server with a third or more of the validators is refused; 4 servers with one each are fine.
func TestSpread(t *testing.T) {
	for _, c := range []struct {
		hosts []string
		ok    bool
	}{
		{[]string{"a", "b", "c", "d"}, true},
		{[]string{"a", "a", "b", "c"}, false},
		{[]string{"a", "b", "c"}, false}, // 3 validators: any one down stops the chain
		{[]string{"a", "a", "b", "c", "d", "e", "f"}, true},
		{[]string{"a", "a", "a", "b", "c", "d", "e"}, false},
		{[]string{"a"}, false},
	} {
		if got := spread(c.hosts) == ""; got != c.ok {
			t.Errorf("%v: ok %v, want %v (%s)", c.hosts, got, c.ok, spread(c.hosts))
		}
	}
}
