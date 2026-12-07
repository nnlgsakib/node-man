package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/nnlgsakib/node-man/internal/operator"
)

func TestJoinTemplate(t *testing.T) {
	k, err := loadKind("nira")
	if err != nil || k.Join == "" {
		t.Fatal("no nira join.md", err)
	}
	d := map[string]any{"Network": "testnet", "ChainID": "nira_1-1", "Image": "img:1", "Vars": map[string]string{"timeoutCommit": "2s"},
		"Peers": "id@1.2.3.4:26656", "Endpoints": []map[string]string{{"Name": "rpc", "URL": "https://rpc.x"}}, "Explorer": "https://explorer.x",
		"GenesisSHA256": "abc", "GenesisURL": "https://pub/testnet/genesis.json", "StateSync": "[statesync]\nenable = true",
		"Faucet": "https://faucet.x", "Snapshot": &operator.Latest{Height: "900", Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), URL: "https://pub/testnet/900.tar.gz", SHA256: "def"}}
	text, err := render(k.Join, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--chain-id nira_1-1", "curl -fL -o ~/.nira/config/genesis.json https://pub/testnet/genesis.json",
		`persistent_peers = "id@1.2.3.4:26656"`, `timeout_commit = "2s"`, "enable = true", "Or unpack the data snapshot of height 900 (2026-12-01)",
		"echo \"def  snap.tar.gz\"", "- rpc: https://rpc.x", "- explorer: https://explorer.x", "- faucet (test coins): https://faucet.x"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	d["GenesisURL"], d["StateSync"], d["Snapshot"], d["Endpoints"], d["Explorer"], d["Faucet"] = "", "", nil, nil, nil, ""
	if text, err = render(k.Join, d); err != nil || !strings.Contains(text, "from the network team") || strings.Contains(text, "statesync") || strings.Contains(text, "Public endpoints") {
		t.Fatalf("bare: %v\n%s", err, text)
	}
}
