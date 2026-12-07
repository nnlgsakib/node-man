package ui

import (
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestFaucetTemplate(t *testing.T) {
	k, err := loadKind("nira")
	if err != nil || k.Faucet == "" {
		t.Fatal("no nira faucet.yaml", err)
	}
	for _, site := range []string{"", "site-key"} {
		v := faucetValues{Host: "faucet.x", Provider: "http://nira-rpc.t.svc:8545", Amount: 2.5, Minutes: 60, Symbol: "NIRA", Name: "t", Namespace: "t", CaptchaSite: site}
		text, err := render(k.Faucet, v)
		if err != nil {
			t.Fatal(err)
		}
		kinds := []string{}
		for _, doc := range docSep.Split(text, -1) {
			var m map[string]any
			if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
				t.Fatalf("%v in:\n%s", err, doc)
			}
			if m != nil {
				kinds = append(kinds, m["kind"].(string))
			}
		}
		if strings.Join(kinds, ",") != "Deployment,Service,Ingress" {
			t.Fatal(kinds)
		}
		for _, want := range []string{"-faucet.amount=2.5", "-faucet.minutes=60", "t-ratelimit@kubernetescrd", `value: "http://nira-rpc.t.svc:8545"`} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q", want)
			}
		}
		if strings.Contains(text, "hcaptcha") != (site != "") {
			t.Errorf("captcha %q: flags wrong", site)
		}
	}
}
