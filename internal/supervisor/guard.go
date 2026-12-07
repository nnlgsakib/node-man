package supervisor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// guard: a proxy to the node's port target on localhost that refuses what g does not allow, like
// CosmoGuard in front of public RPC: bodies over MaxBody, batches over MaxBatch, JSON-RPC methods
// (or URL paths) not allowed. WebSocket upgrades pass through.
func guard(g v1.Guard, target int32) http.Handler {
	if g.MaxBody == 0 {
		g.MaxBody = 1 << 20
	}
	if g.MaxBatch == 0 {
		g.MaxBatch = 20
	}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", target)})
	ok := func(name string) bool {
		for _, d := range g.Deny {
			if strings.HasPrefix(name, d) {
				return false
			}
		}
		for _, a := range g.Allow {
			if strings.HasPrefix(name, a) {
				return true
			}
		}
		return len(g.Allow) == 0
	}
	refuse := func(w http.ResponseWriter, code int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32601, "message": msg}})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := strings.TrimPrefix(r.URL.Path, "/"); p != "" && !ok(p) {
			refuse(w, http.StatusForbidden, "not allowed: /"+p)
			return
		}
		if r.Body != nil && r.Method == http.MethodPost {
			body, err := io.ReadAll(io.LimitReader(r.Body, g.MaxBody+1))
			if err != nil {
				refuse(w, http.StatusBadRequest, "bad request")
				return
			}
			if int64(len(body)) > g.MaxBody {
				refuse(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request over %d bytes", g.MaxBody))
				return
			}
			if len(g.Allow)+len(g.Deny) > 0 {
				var calls []struct{ Method string }
				b := bytes.TrimSpace(body)
				if len(b) > 0 && b[0] == '[' {
					err = json.Unmarshal(b, &calls)
				} else {
					calls = make([]struct{ Method string }, 1)
					err = json.Unmarshal(b, &calls[0])
				}
				if err != nil {
					refuse(w, http.StatusBadRequest, "not JSON-RPC")
					return
				}
				if len(calls) > g.MaxBatch {
					refuse(w, http.StatusBadRequest, fmt.Sprintf("batch over %d calls", g.MaxBatch))
					return
				}
				for _, c := range calls {
					if !ok(c.Method) {
						refuse(w, http.StatusForbidden, "method not allowed: "+c.Method)
						return
					}
				}
			}
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		}
		proxy.ServeHTTP(w, r)
	})
}
