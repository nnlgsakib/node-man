package supervisor

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

func TestGuard(t *testing.T) {
	hits := 0
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; fmt.Fprint(w, "ok") }))
	defer node.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(node.URL, "http://"))
	var target int32
	fmt.Sscan(port, &target)
	evm := httptest.NewServer(guard(v1.Guard{Allow: []string{"eth_", "net_", "web3_"}, MaxBatch: 2, MaxBody: 200}, target))
	comet := httptest.NewServer(guard(v1.Guard{Deny: []string{"unsafe_", "dial_"}}, target))
	defer evm.Close()
	defer comet.Close()
	for _, c := range []struct {
		srv  *httptest.Server
		verb string
		path string
		body string
		code int
	}{
		{evm, "POST", "/", `{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber"}`, 200},
		{evm, "POST", "/", `{"jsonrpc":"2.0","id":1,"method":"debug_traceTransaction"}`, 403},
		{evm, "POST", "/", `[{"method":"eth_chainId"},{"method":"net_version"}]`, 200},
		{evm, "POST", "/", `[{"method":"eth_chainId"},{"method":"admin_peers"}]`, 403},
		{evm, "POST", "/", `[{"method":"eth_a"},{"method":"eth_b"},{"method":"eth_c"}]`, 400},
		{evm, "POST", "/", `{"method":"eth_call","params":["` + strings.Repeat("x", 300) + `"]}`, 413},
		{evm, "POST", "/", `not json`, 400},
		{comet, "GET", "/status", "", 200},
		{comet, "GET", "/unsafe_flush_mempool", "", 403},
		{comet, "POST", "/", `{"method":"dial_peers"}`, 403},
		{comet, "POST", "/", `{"method":"block"}`, 200},
	} {
		req, _ := http.NewRequest(c.verb, c.srv.URL+c.path, strings.NewReader(c.body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.code {
			t.Errorf("%s %s %s: %d, want %d", c.verb, c.path, c.body, resp.StatusCode, c.code)
		}
	}
	if hits != 4 {
		t.Fatalf("node got %d requests, want 4", hits)
	}
}
