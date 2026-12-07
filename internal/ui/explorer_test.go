package ui

import (
	"bytes"
	"strings"
	"testing"
	"text/template"

	"sigs.k8s.io/yaml"
)

// The explorer template renders to its 9 objects, with and without a port and a certificate, and
// with Windows line endings too (a checkout on Windows once made it one object).
func TestExplorerTemplate(t *testing.T) {
	k, err := loadKind("nira")
	if err != nil {
		t.Fatal(err)
	}
	for _, tmpl := range []string{k.Explorer, strings.ReplaceAll(k.Explorer, "\n", "\r\n")} {
		for _, v := range []explorerValues{
			{Host: "localhost", Port: "443", Server: "cp", Archive: "archive0", Title: "devnet", Version: "0.1.0", ChainNumber: "9988991", Testnet: true},
			{Host: "explorer.example.org", Server: "vps1", Archive: "archive0", Title: "testnet", Version: "0.1.0", ChainNumber: "9988992", CertResolver: "letsencrypt"},
			{Host: "explorer.example.org", Server: "vps1", Archive: "archive0", Title: "paused", Version: "0.1.0", Paused: true},
		} {
			var b bytes.Buffer
			if err := template.Must(template.New("").Parse(tmpl)).Execute(&b, v); err != nil {
				t.Fatal(err)
			}
			n := 0
			for i, doc := range docSep.Split(b.String(), -1) {
				var m map[string]any
				if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
					t.Fatalf("%s: doc %d: %v", v.Host, i, err)
				}
				if m != nil {
					n++
				}
			}
			if n != 9 {
				t.Fatalf("%s: %d objects, want 9", v.Host, n)
			}
			if z := strings.Count(b.String(), "replicas: 0"); v.Paused != (z == 4) || (!v.Paused && z != 0) {
				t.Fatalf("%s: paused %v but %d parts at 0 replicas", v.Title, v.Paused, z)
			}
		}
	}
}
