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
	"slices"
	"sort"
	"strings"
	"text/template"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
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

func endpointURL(e v1.Endpoint) string {
	if strings.HasSuffix(e.Port, "-ws") {
		return "wss://" + e.Host
	}
	return "https://" + e.Host
}

// info: everything another operator needs to run a node of this network, and its exports.
func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	ctx, ns := r.Context(), r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	k, err := loadKind(kindOf(c))
	if err != nil {
		reply(w, nil, err)
		return
	}
	out := map[string]any{"chainId": c.Spec.Vars["chainId"], "image": c.Spec.Image, "domain": c.Annotations[domainAnnot],
		"publicP2P": k.Net.PublicP2P.Port != "", "import": slices.Sorted(maps.Keys(k.Net.Import))}
	if g, err := s.genesisOf(ctx, c); err == nil {
		sum := sha256.Sum256(g)
		var gj struct {
			GenesisTime string `json:"genesis_time"`
		}
		json.Unmarshal(g, &gj)
		out["genesis"] = map[string]any{"sha256": hex.EncodeToString(sum[:]), "time": gj.GenesisTime, "size": len(g)}
	}
	type peer struct{ Node, Role, Host, Peer string }
	peers := []peer{}
	var nl v1.NodeList
	s.c.List(ctx, &nl, client.InNamespace(ns))
	if pp := k.Net.PublicP2P; pp.Port != "" {
		for _, n := range nl.Items {
			if !slices.Contains(n.Spec.Public, pp.Port) {
				continue
			}
			p := ""
			if id := n.Status.Fields["id"]; id != "" {
				p, _ = render(pp.Peer, map[string]string{"ID": id, "IP": s.serverIP(ctx, n.Spec.Host)})
			}
			peers = append(peers, peer{n.Name, n.Spec.Role, n.Spec.Host, p})
		}
	}
	out["peers"] = peers
	eps := []map[string]string{}
	for _, e := range c.Spec.Endpoints {
		eps = append(eps, map[string]string{"name": e.Name, "port": e.Port, "url": endpointURL(e)})
	}
	out["endpoints"] = eps
	var ing networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: explorerName}, &ing) == nil {
		var v explorerValues
		json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
		if v.Host == "" && len(ing.Spec.Rules) > 0 {
			v.Host = ing.Spec.Rules[0].Host
		}
		u := "https://" + v.Host
		if v.Port != "" {
			u += ":" + v.Port
		}
		out["explorer"] = u
	}
	reply(w, out, nil)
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
		if sec.Name == "network-keys" || strings.HasSuffix(sec.Name, "-keys") {
			for key, val := range sec.Data {
				files[sec.Name+"/"+key] = val
			}
		}
	}
	if len(files) == 0 {
		bad(w, "this network has no keys stored here")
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

// setDomain: the network's own domain. Its endpoints (the chain kind's list) become
// <name>.<domain> on HTTPS with the rate limit; a deployed explorer moves to explorer.<domain>.
func (s *Server) setDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain      string
		LetsEncrypt bool
	}
	if !readJSON(w, r, &in) {
		return
	}
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.Domain), "."))
	if errs := validation.IsDNS1123Subdomain(d); len(errs) > 0 || !strings.Contains(d, ".") {
		bad(w, "domain: a name like testnet.example.org")
		return
	}
	ctx, ns := r.Context(), r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	k, err := loadKind(kindOf(c))
	if err != nil || len(k.Net.Domain.Endpoints) == 0 {
		bad(w, "this chain kind has no endpoints for a domain")
		return
	}
	for _, e := range k.Net.Domain.Endpoints {
		e.Host = e.Name + "." + d
		if i := slices.IndexFunc(c.Spec.Endpoints, func(x v1.Endpoint) bool { return x.Name == e.Name }); i >= 0 {
			c.Spec.Endpoints[i] = e
		} else {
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
	a[entryPoints] = "websecure"
	a[middlewares] = ns + "-ratelimit@kubernetescrd"
	resolver := ""
	if in.LetsEncrypt {
		resolver = "letsencrypt"
		a[certResolver] = resolver
	} else {
		delete(a, certResolver)
	}
	if err := s.rateLimit(ctx, ns); err != nil {
		reply(w, nil, err)
		return
	}
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[domainAnnot] = d
	if err := s.c.Update(ctx, c); err != nil {
		reply(w, nil, err)
		return
	}
	var ing networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: explorerName}, &ing) == nil {
		var v explorerValues
		json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
		if v.Host != "" { // deployed by the dashboard: it knows its values
			v.Host, v.Port, v.CertResolver = "explorer."+d, "", resolver
			for _, e := range c.Spec.Endpoints {
				if e.Port == "evm" {
					v.RPCURL = "https://" + e.Host
				}
			}
			if err := s.applyExplorer(ctx, ns, k.Explorer, v); err != nil {
				reply(w, nil, fmt.Errorf("explorer: %w", err))
				return
			}
		}
	}
	reply(w, "ok", nil)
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
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: explorerName}, &ing) == nil && len(ing.Spec.Rules) > 0 {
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
	if errs := validation.IsDNS1123Subdomain(h); len(errs) > 0 || !strings.Contains(h, ".") {
		bad(w, "address: a name like dashboard.example.org")
		return
	}
	backend := map[string]any{"service": map[string]any{"name": "node-man-ui", "port": map[string]any{"number": int64(80)}}}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
		"metadata": map[string]any{"name": "node-man-ui", "namespace": s.ns,
			"annotations": map[string]any{entryPoints: "websecure", certResolver: "letsencrypt"}},
		"spec": map[string]any{
			"tls":   []any{map[string]any{"hosts": []any{h}}},
			"rules": []any{map[string]any{"host": h, "http": map[string]any{"paths": []any{map[string]any{"path": "/", "pathType": "Prefix", "backend": backend}}}}},
		},
	}}
	reply(w, "ok", s.c.Patch(r.Context(), u, client.Apply, client.FieldOwner("node-man-ui"), client.ForceOwnership))
}
