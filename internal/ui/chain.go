package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/supervisor"
)

// A network's chain-level side: what other operators need to join it (genesis, bootstrap peers,
// endpoints), exports (genesis, keys, a node's data), its own domain and the DNS that needs.

const (
	domainAnnot  = "node-man.io/domain"
	leAnnot      = "node-man.io/letsencrypt"
	publishAnnot = "node-man.io/publish" // published names (rpc, ws, explorer, ...); none: all
	certResolver = "traefik.ingress.kubernetes.io/router.tls.certresolver"
	entryPoints  = "traefik.ingress.kubernetes.io/router.entrypoints"
	middlewares  = "traefik.ingress.kubernetes.io/router.middlewares"
)

func (s *Server) genesisOf(ctx context.Context, c *v1.Chain) ([]byte, error) {
	name := "genesis"
	if c.Spec.Genesis != nil && c.Spec.Genesis.ConfigMap != "" {
		name = c.Spec.Genesis.ConfigMap
	}
	var cm corev1.ConfigMap
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &cm); err != nil {
		return nil, fmt.Errorf("genesis (ConfigMap %s): %w", name, err)
	}
	if g, ok := cm.Data["genesis.json"]; ok {
		return []byte(g), nil
	}
	return cm.BinaryData["genesis.json"], nil
}

// serverIP: where the internet reaches a server: its external IP, else its internal one.
func (s *Server) serverIP(ctx context.Context, name string) string {
	var n corev1.Node
	if s.c.Get(ctx, client.ObjectKey{Name: name}, &n) != nil {
		return ""
	}
	ip := ""
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeExternalIP {
			return a.Address
		}
		if a.Type == corev1.NodeInternalIP {
			ip = a.Address
		}
	}
	return ip
}

func render(tmpl string, data any) (string, error) {
	t, err := template.New("").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	err = t.Execute(&b, data)
	return b.String(), err
}

type chainPeer struct{ Node, Role, Host, Peer, Via string } // Via: the relay server, if any

// info: everything another operator needs to run a node of this network, and its exports.
func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	out, _, _, err := s.chainInfo(r)
	reply(w, out, err)
}

func (s *Server) chainInfo(r *http.Request) (map[string]any, *v1.Chain, *kind, error) {
	ctx, ns := r.Context(), r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		return nil, nil, nil, err
	}
	k, err := loadKind(kindOf(c))
	if err != nil {
		return nil, nil, nil, err
	}
	out := map[string]any{"chainId": c.Spec.Vars["chainId"], "image": c.Spec.Image, "domain": c.Annotations[domainAnnot],
		"publicP2P": k.Net.PublicP2P.Port != "", "import": slices.Sorted(maps.Keys(k.Net.Import)), "join": k.Join != "", "joinSteps": len(k.Net.Join.Tx) > 0, "spread": !testProfile(s.profileOf(ctx, ns)),
		"letsEncrypt": c.Annotations[leAnnot] != "false",
		"admin":       c.Annotations[adminAnnot], "adminKept": c.Annotations[adminKeptAnnot] == "true"}
	pub := []string{}
	names := s.publishable(ctx, c)
	for _, n := range names {
		if published(c, n) {
			pub = append(pub, n)
		}
	}
	out["publishable"], out["publish"] = names, pub
	if g, err := s.genesisOf(ctx, c); err == nil {
		sum := sha256.Sum256(g)
		var gj struct {
			GenesisTime string `json:"genesis_time"`
		}
		json.Unmarshal(g, &gj)
		out["genesis"] = map[string]any{"sha256": hex.EncodeToString(sum[:]), "time": gj.GenesisTime, "size": len(g)}
	}
	peers := []chainPeer{}
	var nl v1.NodeList
	s.c.List(ctx, &nl, client.InNamespace(ns))
	if pp := k.Net.PublicP2P; pp.Port != "" {
		for _, n := range nl.Items {
			ip, port, via, ok := s.p2pAddr(ctx, c, n, pp.Port)
			if !ok {
				continue
			}
			p := ""
			if id := n.Status.Fields["id"]; id != "" {
				p, _ = render(pp.Peer, map[string]any{"ID": id, "IP": ip, "Port": port})
			}
			peers = append(peers, chainPeer{n.Name, n.Spec.Role, n.Spec.Host, p, via})
		}
	}
	out["peers"] = peers
	if k.Net.StateSync.Role != "" {
		out["stateSync"] = s.stateSync(ctx, c, nl.Items, k)
	}
	eps := []map[string]string{}
	for _, e := range c.Spec.Endpoints {
		eps = append(eps, map[string]string{"name": e.Name, "port": e.Port, "url": s.endpointURL(ctx, e)})
	}
	out["endpoints"] = eps
	var ing networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: explorerName}, &ing) == nil {
		var v explorerValues
		json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
		if v.Host == "" && len(ing.Spec.Rules) > 0 {
			v.Host = ing.Spec.Rules[0].Host
		}
		if !v.Private {
			out["explorer"] = appURL(v.Host, v.Port, v.Plain)
		}
	}
	return out, c, k, nil
}

func attachment(w http.ResponseWriter, kind, name string) {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
}

func (s *Server) genesis(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	g, err := s.genesisOf(r.Context(), c)
	if err != nil {
		reply(w, nil, err)
		return
	}
	attachment(w, "application/json", ns+"-genesis.json")
	w.Write(g)
}

// exportKeys: every key Secret of the network (network-keys, <node>-keys) as one .tar.gz, after
// the password and a current code again. Logged.
func (s *Server) exportKeys(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	if !s.a.recheck(r, in.Password, in.Code) {
		http.Error(w, "wrong password or code (5 tries per 10 minutes)", http.StatusForbidden)
		return
	}
	ns := r.PathValue("ns")
	if _, err := s.chainIn(r, ns); err != nil {
		reply(w, nil, err)
		return
	}
	var sl corev1.SecretList
	if err := s.c.List(r.Context(), &sl, client.InNamespace(ns)); err != nil {
		reply(w, nil, err)
		return
	}
	files := map[string][]byte{}
	for _, sec := range sl.Items {
		if sec.Name == "network-keys" || strings.HasSuffix(sec.Name, "-keys") || strings.HasSuffix(sec.Name, "-operator") {
			for key, val := range sec.Data {
				files[sec.Name+"/"+key] = val
			}
		}
	}
	if len(files) == 0 {
		bad(w, "this network has no keys stored here")
		return
	}
	if only := r.URL.Query().Get("only"); only != "" { // one key file, e.g. network-keys/admin.key: for a wallet's import
		key, ok := files[only]
		if !ok {
			bad(w, only+" is not stored here")
			return
		}
		log.Printf("key %s of %s exported to %s", only, ns, clientIP(r))
		attachment(w, "text/plain", ns+"-"+path.Base(only))
		w.Write(key)
		return
	}
	b, err := tgz(files)
	if err != nil {
		reply(w, nil, err)
		return
	}
	log.Printf("keys of %s exported (%d files) to %s", ns, len(files), clientIP(r))
	attachment(w, "application/gzip", ns+"-keys.tar.gz")
	w.Write(b)
}

// tgz: files (path: content) as a .tar.gz, in name order, owner-only.
func tgz(files map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, n := range slices.Sorted(maps.Keys(files)) {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: int64(len(files[n])), ModTime: time.Now()}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(files[n]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// nodeSnapshot streams a node's data (the chain's snapshot paths, .tar.gz) from its supervisor,
// which stops the node meanwhile. Validators never serve theirs (it holds their signing state).
func (s *Server) nodeSnapshot(w http.ResponseWriter, r *http.Request) {
	ctx, ns, name := r.Context(), r.PathValue("ns"), r.PathValue("name")
	var n v1.Node
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &n); err != nil {
		reply(w, nil, err)
		return
	}
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if c.Spec.Roles[n.Spec.Role].Signer {
		bad(w, "a validator's data is never exported: it holds its signing state. Export an RPC, full or archive node's")
		return
	}
	var sec corev1.Secret
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name + "-node-man-auth"}, &sec); err != nil {
		reply(w, nil, err)
		return
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s.%s.svc:%d/snapshot", name, ns, supervisor.Port), nil)
	req.Header.Set("Authorization", "Bearer "+string(sec.Data["snapshot"]))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		reply(w, nil, err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		http.Error(w, strings.TrimSpace(string(b)), res.StatusCode)
		return
	}
	log.Printf("data of %s/%s exported to %s", ns, name, clientIP(r))
	attachment(w, "application/gzip", fmt.Sprintf("%s-%s-%s.tar.gz", ns, name, time.Now().UTC().Format("20060102-1504")))
	io.Copy(w, res.Body)
}

// setDomain: the network's own domain, and which of its services are published under it. A
// published endpoint (the chain kind's list) becomes <name>.<domain> (Cloudflare mode: flattened,
// see hostFor) with the rate limit; a deployed explorer and faucet move under it too. Services
// not published stay local: no endpoint, no public router.
func (s *Server) setDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain      string
		LetsEncrypt bool
		Publish     []string // nil: as before
	}
	if !readJSON(w, r, &in) {
		return
	}
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.Domain), "."))
	if errs := validation.IsDNS1123Subdomain(d); len(errs) > 0 || !strings.Contains(d, ".") {
		bad(w, "domain: a name like testnet.example.org")
		return
	}
	ctx := r.Context()
	c, err := s.chainIn(r, r.PathValue("ns"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	if in.Publish != nil {
		names := s.publishable(ctx, c)
		for _, p := range in.Publish {
			if !slices.Contains(names, p) {
				bad(w, fmt.Sprintf("unknown service %s (this network has: %s)", p, strings.Join(names, ", ")))
				return
			}
		}
		if c.Annotations == nil {
			c.Annotations = map[string]string{}
		}
		c.Annotations[publishAnnot] = strings.Join(in.Publish, ",")
		if len(in.Publish) == 0 {
			c.Annotations[publishAnnot] = "-" // nothing published (no annotation: everything)
		}
	}
	if err := s.applyDomain(ctx, c, d, in.LetsEncrypt); err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, "ok", s.syncTunnel(ctx))
}

// publishable: the services a domain can publish: the chain kind's endpoints, and the explorer
// and faucet when deployed.
func (s *Server) publishable(ctx context.Context, c *v1.Chain) []string {
	var names []string
	if k, err := loadKind(kindOf(c)); err == nil {
		for _, e := range k.Net.Domain.Endpoints {
			names = append(names, e.Name)
		}
	}
	var ing networkingv1.Ingress
	for _, app := range []string{explorerName, faucetName} {
		if s.c.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: app}, &ing) == nil {
			names = append(names, app)
		}
	}
	return names
}

// published: whether the network publishes name (no choice made yet: everything).
func published(c *v1.Chain, name string) bool {
	p, ok := c.Annotations[publishAnnot]
	return !ok || slices.Contains(strings.Split(p, ","), name)
}

// applyDomain puts the network's published names under d, for the current public access mode.
func (s *Server) applyDomain(ctx context.Context, c *v1.Chain, d string, letsEncrypt bool) error {
	ns := c.Namespace
	k, err := loadKind(kindOf(c))
	if err != nil || len(k.Net.Domain.Endpoints) == 0 {
		return fmt.Errorf("this chain kind has no endpoints for a domain")
	}
	edge := s.edge(ctx)
	for _, e := range k.Net.Domain.Endpoints {
		i := slices.IndexFunc(c.Spec.Endpoints, func(x v1.Endpoint) bool { return x.Name == e.Name })
		switch {
		case !published(c, e.Name) && i >= 0: // local: the operator removes its Service and Ingress
			c.Spec.Endpoints = slices.Delete(c.Spec.Endpoints, i, i+1)
		case !published(c, e.Name):
		case i >= 0:
			e.Host = s.hostFor(ctx, e.Name, d)
			c.Spec.Endpoints[i] = e
		default:
			e.Host = s.hostFor(ctx, e.Name, d)
			c.Spec.Endpoints = append(c.Spec.Endpoints, e)
		}
	}
	if c.Spec.Ingress == nil {
		c.Spec.Ingress = &v1.Ingress{}
	}
	if c.Spec.Ingress.Annotations == nil {
		c.Spec.Ingress.Annotations = map[string]string{}
	}
	a := c.Spec.Ingress.Annotations
	edge.annotate(a, letsEncrypt)
	a[middlewares] = ns + "-ratelimit@kubernetescrd"
	if err := s.rateLimit(ctx, ns); err != nil {
		return err
	}
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[domainAnnot] = d
	c.Annotations[leAnnot] = strconv.FormatBool(letsEncrypt)
	if err := s.c.Update(ctx, c); err != nil {
		return err
	}
	rpc := ""
	for _, e := range c.Spec.Endpoints {
		if e.Port == "evm" {
			rpc = edge.url(e.Host, false)
		}
	}
	var ing networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: explorerName}, &ing) == nil {
		var v explorerValues
		json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
		if v.Host != "" { // deployed by the dashboard: it knows its values
			v.Host, v.RPCURL, v.Private = s.hostFor(ctx, "explorer", d), rpc, !published(c, explorerName)
			s.edgeValues(ctx, letsEncrypt, &v.Port, &v.CertResolver, &v.Plain)
			if err := s.applyExplorer(ctx, ns, k.Explorer, v); err != nil {
				return fmt.Errorf("explorer: %w", err)
			}
		}
	}
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: faucetName}, &ing) == nil && k.Faucet != "" {
		var v faucetValues
		json.Unmarshal([]byte(ing.Annotations["node-man.io/"+faucetName]), &v)
		if v.Host != "" {
			v.Host, v.Private = s.hostFor(ctx, "faucet", d), !published(c, faucetName)
			var port string
			s.edgeValues(ctx, letsEncrypt, &port, &v.CertResolver, &v.Plain)
			v.ProxyCount = s.proxyCount(ctx)
			if err := s.applyApp(ctx, ns, faucetName, k.Faucet, v); err != nil {
				return fmt.Errorf("faucet: %w", err)
			}
		}
	}
	return nil
}

// edgeIPs: the public IPs of the servers running the HTTPS entrance (Traefik).
func (s *Server) edgeIPs(ctx context.Context) []string {
	var pods corev1.PodList
	s.c.List(ctx, &pods, client.InNamespace("kube-system"), client.MatchingLabels{"app.kubernetes.io/name": "traefik"})
	var ips []string
	for _, p := range pods.Items {
		if ip := s.serverIP(ctx, p.Spec.NodeName); ip != "" && !slices.Contains(ips, ip) {
			ips = append(ips, ip)
		}
	}
	return ips
}

// dns: each public name of the network (endpoints, explorer) and whether it points at the edge.
func (s *Server) dns(w http.ResponseWriter, r *http.Request) {
	ctx, ns := r.Context(), r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	hosts := []string{}
	for _, e := range c.Spec.Endpoints {
		hosts = append(hosts, e.Host)
	}
	var ing networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: explorerName}, &ing) == nil && len(ing.Spec.Rules) > 0 && !local(&ing) {
		hosts = append(hosts, ing.Spec.Rules[0].Host)
	}
	edge := s.edgeIPs(ctx)
	type rec struct {
		Host string
		Got  []string
		OK   bool
	}
	recs := []rec{}
	for _, h := range slices.Compact(slices.Sorted(slices.Values(hosts))) {
		if strings.HasSuffix(h, ".localhost") { // this machine only: browsers resolve it themselves
			recs = append(recs, rec{h, []string{"127.0.0.1"}, true})
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		got, _ := net.DefaultResolver.LookupHost(lctx, h)
		cancel()
		sort.Strings(got)
		ok := len(got) > 0
		for _, ip := range got {
			ok = ok && slices.Contains(edge, ip)
		}
		recs = append(recs, rec{h, got, ok})
	}
	reply(w, map[string]any{"edge": edge, "records": recs}, nil)
}

// dashboardHost: the dashboard's own HTTPS address (Ingress node-man-ui, Let's Encrypt).
func (s *Server) dashboardHost(ctx context.Context) string {
	var ing networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: s.ns, Name: "node-man-ui"}, &ing) == nil && len(ing.Spec.Rules) > 0 {
		return ing.Spec.Rules[0].Host
	}
	return ""
}

func (s *Server) setDashboardHost(w http.ResponseWriter, r *http.Request) {
	var in struct{ Host string }
	if !readJSON(w, r, &in) {
		return
	}
	h := strings.ToLower(strings.TrimSpace(in.Host))
	if s.a.open && s.edge(r.Context()).Mode != "test" {
		bad(w, "this dashboard runs without login (NODE_MAN_UI_NO_LOGIN): it never gets a public address")
		return
	}
	if errs := validation.IsDNS1123Subdomain(h); len(errs) > 0 || !strings.Contains(h, ".") {
		bad(w, "address: a name like dashboard.example.org")
		return
	}
	if err := s.applyDashboardHost(r.Context(), h); err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, "ok", s.syncTunnel(r.Context()))
}

// applyDashboardHost: Ingress node-man-ui on h, for the current public access mode.
func (s *Server) applyDashboardHost(ctx context.Context, h string) error {
	ann := map[string]string{}
	s.edge(ctx).annotate(ann, true)
	a := map[string]any{}
	for k, v := range ann {
		a[k] = v
	}
	backend := map[string]any{"service": map[string]any{"name": "node-man-ui", "port": map[string]any{"number": int64(80)}}}
	spec := map[string]any{
		"rules": []any{map[string]any{"host": h, "http": map[string]any{"paths": []any{map[string]any{"path": "/", "pathType": "Prefix", "backend": backend}}}}},
	}
	if !s.edge(ctx).plain() {
		spec["tls"] = []any{map[string]any{"hosts": []any{h}}}
	}
	// replaced whole (an old tls block or resolver must go): delete, then apply
	s.c.Delete(ctx, &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "node-man-ui", Namespace: s.ns}})
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
		"metadata": map[string]any{"name": "node-man-ui", "namespace": s.ns, "annotations": a},
		"spec":     spec,
	}}
	return s.c.Patch(ctx, u, client.Apply, client.FieldOwner("node-man-ui"), client.ForceOwnership)
}

// stateSync: CometBFT [statesync] settings for an outsider's node: a trust height one snapshot
// interval below the newest snapshot, and its block hash, read from a running node of the role.
func (s *Server) stateSync(ctx context.Context, c *v1.Chain, nodes []v1.Node, k *kind) map[string]any {
	ss := k.Net.StateSync
	var port int32
	for _, p := range c.Spec.Ports {
		if p.Name == ss.Port {
			port = p.Port
		}
	}
	out := map[string]any{"every": ss.Every, "role": ss.Role}
	for _, e := range c.Spec.Endpoints {
		if e.Port == ss.Port {
			out["rpc"] = s.endpointURL(ctx, e)
		}
	}
	get := func(base, path string, v any) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		return json.NewDecoder(res.Body).Decode(v)
	}
	for _, n := range nodes {
		if n.Spec.Role != ss.Role || n.Status.Phase != "Running" {
			continue
		}
		base := fmt.Sprintf("http://%s.%s.svc:%d", n.Name, n.Namespace, port)
		var st struct {
			Result struct {
				SyncInfo struct {
					Height string `json:"latest_block_height"`
				} `json:"sync_info"`
			}
		}
		if get(base, "/status", &st) != nil {
			continue
		}
		var h int64
		fmt.Sscan(st.Result.SyncInfo.Height, &h)
		trust := h/ss.Every*ss.Every - ss.Every
		if trust < 1 {
			out["firstAt"] = 2 * ss.Every
			return out
		}
		var b struct {
			Result struct {
				BlockID struct {
					Hash string `json:"hash"`
				} `json:"block_id"`
			}
		}
		if get(base, fmt.Sprintf("/block?height=%d", trust), &b) == nil && b.Result.BlockID.Hash != "" {
			out["trustHeight"], out["trustHash"] = trust, b.Result.BlockID.Hash
			rpc, _ := out["rpc"].(string)
			if rpc == "" {
				rpc = "<a CometBFT RPC endpoint>"
			}
			out["config"] = fmt.Sprintf("[statesync]\nenable = true\nrpc_servers = \"%s,%s\"\ntrust_height = %d\ntrust_hash = \"%s\"\ntrust_period = \"168h0m0s\"",
				rpc, rpc, trust, b.Result.BlockID.Hash)
		}
		return out
	}
	return out
}

// join: the chain kind's join guide (join.md) for this network, as a Markdown download. With
// storage, the genesis goes there too, for a download link in it.
func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	out, c, k, err := s.chainInfo(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if k.Join == "" {
		bad(w, "this chain kind has no join guide")
		return
	}
	ctx, ns := r.Context(), r.PathValue("ns")
	var peers []string
	for _, p := range out["peers"].([]chainPeer) {
		if p.Peer != "" {
			peers = append(peers, p.Peer)
		}
	}
	var eps []map[string]string
	for _, e := range c.Spec.Endpoints {
		eps = append(eps, map[string]string{"Name": e.Name, "URL": s.endpointURL(ctx, e)})
	}
	d := map[string]any{"Network": ns, "ChainID": c.Spec.Vars["chainId"], "Image": c.Spec.Image, "Vars": c.Spec.Vars,
		"Peers": strings.Join(peers, ","), "Endpoints": eps, "Explorer": out["explorer"],
		"GenesisSHA256": "", "GenesisURL": "", "StateSync": "", "Snapshot": nil, "Faucet": ""}
	var fi networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: faucetName}, &fi) == nil && len(fi.Spec.Rules) > 0 && !local(&fi) {
		d["Faucet"] = s.edge(ctx).url(fi.Spec.Rules[0].Host, false)
	}
	if ss, ok := out["stateSync"].(map[string]any); ok && ss["config"] != nil {
		d["StateSync"] = ss["config"]
	}
	if g, err := s.genesisOf(ctx, c); err == nil {
		sum := sha256.Sum256(g)
		d["GenesisSHA256"] = hex.EncodeToString(sum[:])
		if st, _, _ := s.store(ctx); st != nil {
			if d["GenesisURL"], err = st.Publish(ctx, ns+"/genesis.json", g, "application/json"); err != nil {
				reply(w, nil, err)
				return
			}
			if l, err := st.Latest(ctx, ns); err == nil && l != nil && l.URL != "" {
				d["Snapshot"] = l
			}
		}
	}
	text, err := render(k.Join, d)
	if err != nil {
		reply(w, nil, err)
		return
	}
	attachment(w, "text/markdown; charset=utf-8", ns+"-join.md")
	io.WriteString(w, text)
}
