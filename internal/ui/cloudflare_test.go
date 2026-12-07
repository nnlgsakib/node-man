package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

func TestFlatHost(t *testing.T) {
	zones := []string{"example.org", "net.example.org", "other.io"}
	for _, c := range [][2]string{
		{flatHost("rpc", "testnet.example.org", zoneOf("testnet.example.org", zones)), "rpc-testnet.example.org"},
		{flatHost("rpc", "example.org", zoneOf("example.org", zones)), "rpc.example.org"},
		{flatHost("rpc", "a.b.example.org", zoneOf("a.b.example.org", zones)), "rpc-a-b.example.org"},
		{flatHost("rpc", "x.net.example.org", zoneOf("x.net.example.org", zones)), "rpc-x.net.example.org"}, // longest zone wins
		{flatHost("rpc", "x.nowhere.com", zoneOf("x.nowhere.com", zones)), "rpc.x.nowhere.com"},
	} {
		if c[0] != c[1] {
			t.Errorf("got %s, want %s", c[0], c[1])
		}
	}
}

func TestEdgeURL(t *testing.T) {
	for _, c := range []struct {
		e    edgeConf
		ws   bool
		want string
	}{
		{edgeConf{Mode: "domain"}, false, "https://h"},
		{edgeConf{Mode: "cloudflare"}, true, "wss://h"},
		{edgeConf{Mode: "test", Port: 80}, false, "http://h"},
		{edgeConf{Mode: "test", Port: 18080}, true, "ws://h:18080"},
	} {
		if got := c.e.url("h", c.ws); got != c.want {
			t.Errorf("%+v: %s, want %s", c.e, got, c.want)
		}
	}
	a := map[string]string{certResolver: "letsencrypt"}
	edgeConf{Mode: "test"}.annotate(a, true)
	if a[entryPoints] != "web" || a[certResolver] != "" {
		t.Fatal(a)
	}
	edgeConf{Mode: "cloudflare"}.annotate(a, true)
	if a[entryPoints] != "websecure" || a[certResolver] != "" {
		t.Fatal(a)
	}
	edgeConf{Mode: "domain"}.annotate(a, true)
	if a[certResolver] != "letsencrypt" {
		t.Fatal(a)
	}
}

func TestDNSPlan(t *testing.T) {
	tgt := "tid.cfargotunnel.com"
	recs := []cfRecord{
		{ID: "1", Type: "CNAME", Name: "rpc.x.org", Content: tgt},         // ours, kept
		{ID: "2", Type: "A", Name: "ws.x.org", Content: "1.2.3.4"},        // edge A record: replaced
		{ID: "3", Type: "A", Name: "api.x.org", Content: "9.9.9.9"},       // someone else's: conflict
		{ID: "4", Type: "CNAME", Name: "old.x.org", Content: tgt},         // ours, host gone: deleted
		{ID: "5", Type: "TXT", Name: "rpc.x.org", Content: "v=spf1 -all"}, // other types ignored
	}
	add, del, conflicts := dnsPlan([]string{"rpc.x.org", "ws.x.org", "api.x.org", "new.x.org"}, recs, tgt, []string{"1.2.3.4"})
	if !slices.Equal(add, []string{"ws.x.org", "new.x.org"}) {
		t.Errorf("add %v", add)
	}
	ids := []string{}
	for _, r := range del {
		ids = append(ids, r.ID)
	}
	if !slices.Equal(ids, []string{"2", "4"}) {
		t.Errorf("del %v", ids)
	}
	if !slices.Equal(conflicts, []string{"api.x.org"}) {
		t.Errorf("conflicts %v", conflicts)
	}
}

// fakeCF: the Cloudflare API calls node-man makes, with their state.
type fakeCF struct {
	mu      sync.Mutex
	tunnels []string
	config  map[string]any
	records map[string]cfRecord
	n       int
}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ok := func(v any) { json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v}) }
	if r.Header.Get("Authorization") != "Bearer good" {
		json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []any{map[string]any{"code": 1000, "message": "Invalid API Token"}}})
		return
	}
	body, _ := io.ReadAll(r.Body)
	p := r.URL.Path
	switch {
	case r.Method == "GET" && p == "/zones":
		ok([]any{map[string]any{"id": "z1", "name": "example.org", "account": map[string]any{"id": "acc"}}})
	case r.Method == "GET" && p == "/accounts/acc/cfd_tunnel":
		l := []any{}
		for _, id := range f.tunnels {
			l = append(l, map[string]any{"id": id})
		}
		ok(l)
	case r.Method == "POST" && p == "/accounts/acc/cfd_tunnel":
		f.tunnels = append(f.tunnels, "tid")
		ok(map[string]any{"id": "tid"})
	case r.Method == "GET" && p == "/accounts/acc/cfd_tunnel/tid/token":
		ok("run-token")
	case r.Method == "PUT" && p == "/accounts/acc/cfd_tunnel/tid/configurations":
		json.Unmarshal(body, &f.config)
		ok(nil)
	case r.Method == "GET" && p == "/zones/z1/dns_records":
		l := []cfRecord{}
		for _, rec := range f.records {
			l = append(l, rec)
		}
		ok(l)
	case r.Method == "POST" && p == "/zones/z1/dns_records":
		var rec cfRecord
		json.Unmarshal(body, &rec)
		f.n++
		rec.ID = string(rune('a' + f.n))
		f.records[rec.ID] = rec
		ok(rec)
	case r.Method == "DELETE" && strings.HasPrefix(p, "/zones/z1/dns_records/"):
		delete(f.records, strings.TrimPrefix(p, "/zones/z1/dns_records/"))
		ok(nil)
	default:
		http.Error(w, "unexpected "+r.Method+" "+p, 404)
	}
}

func TestCloudflareTunnel(t *testing.T) {
	f := &fakeCF{records: map[string]cfRecord{"x": {ID: "x", Type: "A", Name: "www.example.org", Content: "1.2.3.4"}}} // not ours: left alone
	api := httptest.NewServer(f)
	defer api.Close()
	cfAPI = api.URL
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	v1.AddToScheme(sch)
	ing := func(name, host string) *networkingv1.Ingress {
		return &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "testnet"},
			Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: host}}}}
	}
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(
		ing("rpc", "rpc-testnet.example.org"), ing("explorer", "explorer-testnet.example.org"), ing("lab", "lab.localhost"),
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: edgeMap, Namespace: "node-man"}, Data: map[string]string{"mode": "cloudflare"}},
	).Build()
	s := &Server{c: c, ns: "node-man"}
	call := func(tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PUT", "/", strings.NewReader(`{"Token":"`+tok+`"}`))
		w := httptest.NewRecorder()
		s.connectCloudflare(w, r)
		return w
	}
	if w := call("bad"); w.Code != 400 || !strings.Contains(w.Body.String(), "Invalid API Token") {
		t.Fatalf("bad token: %d %s", w.Code, w.Body)
	}
	if w := call("good"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	call(`curl \"https://api.cloudflare.com/client/v4/user/tokens/verify\" -H \"Authorization: Bearer good\"`) // again, as the test line Cloudflare shows: the same tunnel, not a second one
	if len(f.tunnels) != 1 {
		t.Fatalf("tunnels %v", f.tunnels)
	}
	ctx := context.Background()
	st, _ := s.cloudflare(ctx)
	if st.Tunnel != "tid" || st.RunToken != "run-token" || !slices.Equal(st.Zones, []string{"example.org"}) {
		t.Fatalf("%+v", st)
	}
	if h := s.hostFor(ctx, "faucet", "testnet.example.org"); h != "faucet-testnet.example.org" {
		t.Fatal(h)
	}
	if err := s.syncTunnel(ctx); err != nil {
		t.Fatal(err)
	}
	routes := f.config["config"].(map[string]any)["ingress"].([]any)
	if len(routes) != 3 || routes[0].(map[string]any)["hostname"] != "explorer-testnet.example.org" ||
		routes[2].(map[string]any)["service"] != "http_status:404" {
		t.Fatalf("routes %v", routes)
	}
	names := []string{}
	for _, r := range f.records {
		if r.ID == "x" {
			continue
		}
		if r.Type != "CNAME" || r.Content != "tid.cfargotunnel.com" || !r.Proxied {
			t.Fatalf("record %+v", r)
		}
		names = append(names, r.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"explorer-testnet.example.org", "rpc-testnet.example.org"}) {
		t.Fatalf("records %v", names)
	}
	// Traefik: hidden, trusts the pods; cloudflared runs
	hc := &unstructured.Unstructured{}
	hc.SetAPIVersion("helm.cattle.io/v1")
	hc.SetKind("HelmChartConfig")
	if err := c.Get(ctx, client.ObjectKey{Namespace: "kube-system", Name: "traefik"}, hc); err != nil {
		t.Fatal(err)
	}
	vals, _, _ := unstructured.NestedString(hc.Object, "spec", "valuesContent")
	if !strings.Contains(vals, "ClusterIP") || !strings.Contains(vals, trustArg) {
		t.Fatal(vals)
	}
	// back to domain mode: routes and our records gone, Traefik's config removed (it was ours)
	var cm corev1.ConfigMap
	c.Get(ctx, client.ObjectKey{Namespace: "node-man", Name: edgeMap}, &cm)
	cm.Data["mode"] = "domain"
	c.Update(ctx, &cm)
	if s.edge(ctx).Mode != "domain" {
		t.Fatal("mode")
	}
	if err := s.syncTunnel(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.records) != 1 || len(f.config["config"].(map[string]any)["ingress"].([]any)) != 1 {
		t.Fatalf("left %v %v", f.records, f.config)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "kube-system", Name: "traefik"}, hc); err == nil {
		t.Fatal("traefik config still there")
	}
}

// The user's own Traefik values stay; ours come and go.
func TestTraefikMerge(t *testing.T) {
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	hc := &unstructured.Unstructured{}
	hc.SetAPIVersion("helm.cattle.io/v1")
	hc.SetKind("HelmChartConfig")
	hc.SetName("traefik")
	hc.SetNamespace("kube-system")
	unstructured.SetNestedField(hc.Object, "additionalArguments:\n- --log.level=INFO\nservice:\n  spec:\n    externalTrafficPolicy: Local\n", "spec", "valuesContent")
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(hc).Build()
	s := &Server{c: c, ns: "node-man"}
	ctx := context.Background()
	vals := func() string {
		c.Get(ctx, client.ObjectKey{Namespace: "kube-system", Name: "traefik"}, hc)
		v, _, _ := unstructured.NestedString(hc.Object, "spec", "valuesContent")
		return v
	}
	if err := s.traefikForTunnel(ctx, true); err != nil {
		t.Fatal(err)
	}
	s.traefikForTunnel(ctx, true) // twice: no duplicate argument
	v := vals()
	if strings.Count(v, trustArg) != 1 || !strings.Contains(v, "--log.level=INFO") || !strings.Contains(v, "spec:\n    type: ClusterIP") || strings.Contains(v, "externalTrafficPolicy") {
		t.Fatal(v)
	}
	if err := s.traefikForTunnel(ctx, false); err != nil {
		t.Fatal(err)
	}
	v = vals()
	if strings.Contains(v, trustArg) || strings.Contains(v, "ClusterIP") || !strings.Contains(v, "--log.level=INFO") || !strings.Contains(v, "externalTrafficPolicy") {
		t.Fatal(v)
	}
	if hc.GetAnnotations()[ourTraefik] != "" {
		t.Fatal("mark left")
	}
}

// Bootstrap nodes: on their own server's port, or through a relay on another server's next free port.
func TestRelayPorts(t *testing.T) {
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	v1.AddToScheme(sch)
	server := func(name, ip string) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeExternalIP, Address: ip}}}}
	}
	node := func(name, host, relay string, public ...string) *v1.Node {
		n := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "net"}, Spec: v1.NodeSpec{Host: host, Public: public}}
		if relay != "" {
			n.Annotations = map[string]string{relayAnnot: relay}
		}
		return n
	}
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(server("edge", "203.0.113.9"), server("home", "192.168.1.5"),
		node("boot0", "edge", "", "p2p"), node("boot1", "home", "edge:26657")).Build()
	s := &Server{c: c}
	ctx := context.Background()
	used, _ := s.p2pPortsOn(ctx, "edge", "p2p", 26656)
	if used[26656] != "net/boot0" || used[26657] != "net/boot1" || len(used) != 2 {
		t.Fatal(used)
	}
	if used, _ := s.p2pPortsOn(ctx, "home", "p2p", 26656); len(used) != 0 {
		t.Fatal(used)
	}
	ch := &v1.Chain{Spec: v1.ChainSpec{Ports: []v1.Port{{Name: "p2p", Port: 26656}}}}
	var n1 v1.Node
	c.Get(ctx, client.ObjectKey{Namespace: "net", Name: "boot1"}, &n1)
	if ip, port, via, ok := s.p2pAddr(ctx, ch, n1, "p2p"); !ok || ip != "203.0.113.9" || port != 26657 || via != "edge" {
		t.Fatal(ip, port, via, ok)
	}
	c.Get(ctx, client.ObjectKey{Namespace: "net", Name: "boot0"}, &n1)
	if ip, port, _, ok := s.p2pAddr(ctx, ch, n1, "p2p"); !ok || ip != "203.0.113.9" || port != 26656 {
		t.Fatal(ip, port, ok)
	}
}

// A network publishes only the services ticked: the others lose their endpoint, the explorer
// stays deployed but no router serves it; names follow the Cloudflare zone.
func TestPublish(t *testing.T) {
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	v1.AddToScheme(sch)
	vals, _ := json.Marshal(explorerValues{Host: "explorer.old.example.org", Server: "s1", Archive: "archive0", Title: "net", Version: "0.1.0", ChainNumber: "1"})
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(
		&v1.Chain{ObjectMeta: metav1.ObjectMeta{Name: "net", Namespace: "net"}},
		&networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: explorerName, Namespace: "net", Annotations: map[string]string{valuesAnnot: string(vals)}}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: edgeMap, Namespace: "node-man"}, Data: map[string]string{"mode": "cloudflare"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: cfSecret, Namespace: "node-man"}, Data: map[string][]byte{"zones": []byte("example.org")}},
	).Build()
	s := &Server{c: c, ns: "node-man"}
	put := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PUT", "/", strings.NewReader(body))
		r.SetPathValue("ns", "net")
		w := httptest.NewRecorder()
		s.setDomain(w, r)
		return w
	}
	if w := put(`{"Domain":"testnet.example.org","Publish":["rpc","nope"]}`); w.Code != 400 {
		t.Fatalf("unknown service: %d", w.Code)
	}
	if w := put(`{"Domain":"testnet.example.org","Publish":["rpc","comet"]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ctx := context.Background()
	var ch v1.Chain
	c.Get(ctx, client.ObjectKey{Namespace: "net", Name: "net"}, &ch)
	hosts := []string{}
	for _, e := range ch.Spec.Endpoints {
		hosts = append(hosts, e.Host)
	}
	if !slices.Equal(hosts, []string{"rpc-testnet.example.org", "comet-testnet.example.org"}) {
		t.Fatal(hosts)
	}
	if !slices.Equal(s.publishable(ctx, &ch), []string{"rpc", "ws", "comet", "api", "explorer"}) {
		t.Fatal(s.publishable(ctx, &ch))
	}
	var ing networkingv1.Ingress
	c.Get(ctx, client.ObjectKey{Namespace: "net", Name: explorerName}, &ing)
	var v explorerValues
	json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
	if !v.Private || v.Host != "explorer-testnet.example.org" {
		t.Fatalf("explorer %+v", v)
	}
	// the tunnel follows the Chain at once: an unpublished endpoint's Ingress (not yet removed by
	// the operator) and the local explorer get no route
	for _, h := range []string{"rpc-testnet.example.org", "ws-testnet.example.org"} {
		c.Create(ctx, &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: h, Namespace: "net", Labels: map[string]string{"node-man.io/endpoint-of": "net"}},
			Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: h}}}})
	}
	if hs, _ := s.publicHosts(ctx); !slices.Equal(hs, []string{"rpc-testnet.example.org"}) {
		t.Fatal(hs)
	}
	// nothing published
	if w := put(`{"Domain":"testnet.example.org","Publish":[]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	c.Get(ctx, client.ObjectKey{Namespace: "net", Name: "net"}, &ch)
	if len(ch.Spec.Endpoints) != 0 || published(&ch, "rpc") {
		t.Fatal(ch.Spec.Endpoints)
	}
}
