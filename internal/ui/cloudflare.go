package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Cloudflare Tunnel: every public name reaches Traefik through cloudflared (a Deployment, two
// replicas on different servers, outbound connections only), so no server opens 80/443 and
// Cloudflare holds the certificates. From one API token (Account: Cloudflare Tunnel Edit; Zone: DNS
// Edit, Zone Read) node-man makes the tunnel, keeps its routes and the DNS records (proxied CNAMEs
// to the tunnel) in step with the cluster's Ingresses, and lets Traefik see the real client IPs.

const (
	privateClass  = "node-man-private" // Ingress class of local-only apps: no router serves it
	cfSecret      = "node-man-cloudflare"
	cfImage       = "cloudflare/cloudflared:2026.12.0"
	cfTunnelName  = "node-man"
	traefikOrigin = "https://traefik.kube-system.svc:443"
	podCIDR       = "10.42.0.0/16" // ponytail: k3s default; read the cluster's when someone changes it
	trustArg      = "--entryPoints.websecure.forwardedHeaders.trustedIPs=" + podCIDR
	ourTraefik    = "node-man.io/cloudflare"       // on the HelmChartConfig: "made" (ours) or "changed"
	savedTraefik  = "node-man.io/cloudflare-saved" // the Service settings it had before
)

// tunnelHint: what tunnel calls need when Cloudflare refuses them
const tunnelHint = ". The token needs Account · Cloudflare Tunnel · Edit (Read is not enough; newer dashboards may call it Cloudflare One Connector: cloudflared), and Zero Trust set up once on the account (one.dash.cloudflare.com: pick a team name and the Free plan)"

var cfAPI = "https://api.cloudflare.com/client/v4" // tests point it at a fake

type cfState struct {
	Token, Account, Tunnel, RunToken string
	Zones                            []string
}

func (c cfState) status() map[string]any {
	return map[string]any{"connected": c.Tunnel != "", "tunnel": c.Tunnel, "zones": c.Zones, "error": tunnelErr.get()}
}

// tunnelErr: the last sync's error, for Settings.
var tunnelErr = &lastErr{}

type lastErr struct {
	mu sync.Mutex
	s  string
}

func (l *lastErr) set(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.s = ""
	if err != nil {
		l.s = err.Error()
	}
}

func (l *lastErr) get() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s
}

func (s *Server) cloudflare(ctx context.Context) (cfState, error) {
	var sec corev1.Secret
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: s.ns, Name: cfSecret}, &sec); err != nil {
		return cfState{}, client.IgnoreNotFound(err)
	}
	d := func(k string) string { return string(sec.Data[k]) }
	st := cfState{Token: d("token"), Account: d("account"), Tunnel: d("tunnel"), RunToken: d("runToken")}
	if z := d("zones"); z != "" {
		st.Zones = strings.Split(z, ",")
	}
	return st, nil
}

// cf: one call to the Cloudflare API; out gets the envelope's result.
func cf(ctx context.Context, token, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, cfAPI+path, body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var env struct {
		Success bool
		Errors  []struct {
			Code    int
			Message string
		}
		Result json.RawMessage
	}
	if err := json.NewDecoder(res.Body).Decode(&env); err != nil {
		return fmt.Errorf("cloudflare %s %s: %s", method, path, res.Status)
	}
	if !env.Success {
		msgs := []string{}
		for _, e := range env.Errors {
			msgs = append(msgs, fmt.Sprintf("%s (code %d)", e.Message, e.Code))
		}
		return fmt.Errorf("cloudflare: %s", strings.Join(msgs, "; "))
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

type cfZone struct {
	ID, Name string
	Account  struct{ ID string }
}

type cfRecord struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	Comment string `json:"comment,omitempty"`
}

// connectCloudflare: check the token, find its zones and account, make (or reuse) the tunnel.
func (s *Server) connectCloudflare(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token string }
	if !readJSON(w, r, &in) {
		return
	}
	ctx, tok := r.Context(), strings.TrimSpace(in.Token)
	if _, after, ok := strings.Cut(tok, "Bearer "); ok && len(strings.Fields(after)) > 0 { // the test line Cloudflare shows: its token
		tok = strings.Trim(strings.Fields(after)[0], `"'`)
	}
	var zones []cfZone
	if err := cf(ctx, tok, "GET", "/zones?per_page=50", nil, &zones); err != nil {
		if cf(ctx, tok, "GET", "/user/tokens/verify", nil, nil) == nil {
			bad(w, fmt.Sprintf("%v. The token works but cannot list your domains: give it Zone · Zone · Read and Zone · DNS · Edit on your domain", err))
		} else {
			bad(w, fmt.Sprintf("%v. Cloudflare does not accept this token: paste the token itself, the long value shown once right after Create Token (not its name or ID, not the Global API Key, not an Origin CA key); in the token's settings, no IP filter and no end date in the past. If unsure, roll it (… → Roll) and paste the new value", err))
		}
		return
	}
	if len(zones) == 0 {
		bad(w, "the token sees no domains (zones): give it Zone Read and DNS Edit on yours")
		return
	}
	st := cfState{Token: tok, Account: zones[0].Account.ID}
	for _, z := range zones {
		st.Zones = append(st.Zones, z.Name)
	}
	var tunnels []struct{ ID string }
	if err := cf(ctx, tok, "GET", "/accounts/"+st.Account+"/cfd_tunnel?is_deleted=false&name="+cfTunnelName, nil, &tunnels); err != nil {
		bad(w, "listing tunnels: "+err.Error()+tunnelHint)
		return
	}
	if len(tunnels) > 0 {
		st.Tunnel = tunnels[0].ID
	} else {
		var t struct{ ID string }
		if err := cf(ctx, tok, "POST", "/accounts/"+st.Account+"/cfd_tunnel", map[string]any{"name": cfTunnelName, "config_src": "cloudflare"}, &t); err != nil {
			bad(w, "making the tunnel: "+err.Error()+tunnelHint)
			return
		}
		st.Tunnel = t.ID
	}
	if err := cf(ctx, tok, "GET", "/accounts/"+st.Account+"/cfd_tunnel/"+st.Tunnel+"/token", nil, &st.RunToken); err != nil {
		bad(w, "reading the tunnel's run token: "+err.Error()+tunnelHint)
		return
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: s.ns, Name: cfSecret}}
	data := map[string][]byte{"token": []byte(st.Token), "account": []byte(st.Account), "tunnel": []byte(st.Tunnel),
		"runToken": []byte(st.RunToken), "zones": []byte(strings.Join(st.Zones, ","))}
	err := s.c.Get(ctx, client.ObjectKeyFromObject(sec), sec)
	sec.Data = data
	if apierrors.IsNotFound(err) {
		err = s.c.Create(ctx, sec)
	} else if err == nil {
		err = s.c.Update(ctx, sec)
	}
	reply(w, st.status(), err)
}

// disconnectCloudflare: only out of Cloudflare mode; the tunnel is deleted at Cloudflare.
func (s *Server) disconnectCloudflare(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.edge(ctx).Mode == "cloudflare" {
		bad(w, "switch public access to another mode first")
		return
	}
	st, err := s.cloudflare(ctx)
	if err != nil || st.Tunnel == "" {
		reply(w, "ok", err)
		return
	}
	if err := s.syncTunnel(ctx); err != nil { // cleans up out of Cloudflare mode
		reply(w, nil, err)
		return
	}
	cf(ctx, st.Token, "DELETE", "/accounts/"+st.Account+"/cfd_tunnel/"+st.Tunnel, nil, nil)
	reply(w, "ok", client.IgnoreNotFound(s.c.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: s.ns, Name: cfSecret}})))
}

// zoneOf: the zone (of the token's) holding d, "" if none.
func zoneOf(d string, zones []string) string {
	best := ""
	for _, z := range zones {
		if (d == z || strings.HasSuffix(d, "."+z)) && len(z) > len(best) {
			best = z
		}
	}
	return best
}

// flatHost: name under domain d, one level under its zone (Cloudflare's free certificate covers
// zone and *.zone only): rpc + testnet.example.org in zone example.org → rpc-testnet.example.org.
func flatHost(name, d, zone string) string {
	if zone == "" || d == zone {
		return name + "." + d
	}
	return name + "-" + strings.ReplaceAll(strings.TrimSuffix(d, "."+zone), ".", "-") + "." + zone
}

// hostFor: the public name of name (rpc, explorer, ...) under the network's domain d.
func (s *Server) hostFor(ctx context.Context, name, d string) string {
	if s.edge(ctx).Mode != "cloudflare" {
		return name + "." + d
	}
	st, _ := s.cloudflare(ctx)
	return flatHost(name, d, zoneOf(d, st.Zones))
}

// publicHosts: every host of the cluster's Ingresses (endpoints, explorers, faucets, dashboard).
func (s *Server) publicHosts(ctx context.Context) ([]string, error) {
	var l networkingv1.IngressList
	if err := s.c.List(ctx, &l); err != nil {
		return nil, err
	}
	// endpoints: as the Chains list them now (the operator removes an unpublished one's Ingress a
	// moment later)
	var cl v1.ChainList
	if err := s.c.List(ctx, &cl); err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for _, c := range cl.Items {
		for _, e := range c.Spec.Endpoints {
			listed[c.Namespace+"/"+c.Name+"/"+e.Host] = true
		}
	}
	var hosts []string
	for _, ing := range l.Items {
		if local(&ing) {
			continue
		}
		if of := ing.Labels["node-man.io/endpoint-of"]; of != "" && len(ing.Spec.Rules) > 0 && !listed[ing.Namespace+"/"+of+"/"+ing.Spec.Rules[0].Host] {
			continue
		}
		for _, r := range ing.Spec.Rules {
			if r.Host != "" && !strings.HasSuffix(r.Host, ".localhost") {
				hosts = append(hosts, r.Host)
			}
		}
	}
	sort.Strings(hosts)
	return slices.Compact(hosts), nil
}

// dnsPlan: what to change in one zone's records so each host is a proxied CNAME to the tunnel.
// Records of other hosts pointing at the tunnel go; an A record of a host pointing at an edge
// server is replaced (made in domain mode); any other record of a host is a conflict.
func dnsPlan(hosts []string, recs []cfRecord, target string, edge []string) (add []string, del []cfRecord, conflicts []string) {
	byName := map[string][]cfRecord{}
	for _, r := range recs {
		byName[r.Name] = append(byName[r.Name], r)
	}
	for _, h := range hosts {
		ours, other := false, []cfRecord{}
		for _, r := range byName[h] {
			switch {
			case r.Type == "CNAME" && r.Content == target:
				ours = true
			case (r.Type == "A" || r.Type == "AAAA") && slices.Contains(edge, r.Content):
				del = append(del, r)
			case r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME":
				other = append(other, r)
			}
		}
		if len(other) > 0 {
			conflicts = append(conflicts, h)
		} else if !ours {
			add = append(add, h)
		}
	}
	for _, r := range recs {
		if r.Type == "CNAME" && r.Content == target && !slices.Contains(hosts, r.Name) {
			del = append(del, r)
		}
	}
	return add, del, conflicts
}

// syncTunnel: in Cloudflare mode, cloudflared, the tunnel's routes, DNS and Traefik made to
// match the cluster; out of it, all of that undone (when a tunnel exists).
func (s *Server) syncTunnel(ctx context.Context) (err error) {
	defer func() { tunnelErr.set(err) }()
	st, err := s.cloudflare(ctx)
	if err != nil || st.Tunnel == "" {
		return err
	}
	on := s.edge(ctx).Mode == "cloudflare"
	var hosts []string
	if on {
		if hosts, err = s.publicHosts(ctx); err != nil {
			return err
		}
	}
	if err := s.applyCloudflared(ctx, st, on); err != nil {
		return fmt.Errorf("cloudflared: %w", err)
	}
	if err := s.traefikForTunnel(ctx, on); err != nil {
		return fmt.Errorf("traefik: %w", err)
	}
	// routes: each host to Traefik, which routes by host as before
	ingress := []map[string]any{}
	for _, h := range hosts {
		ingress = append(ingress, map[string]any{"hostname": h, "service": traefikOrigin,
			"originRequest": map[string]any{"noTLSVerify": true, "originServerName": h, "http2Origin": true}})
	}
	ingress = append(ingress, map[string]any{"service": "http_status:404"})
	if err := cf(ctx, st.Token, "PUT", "/accounts/"+st.Account+"/cfd_tunnel/"+st.Tunnel+"/configurations",
		map[string]any{"config": map[string]any{"ingress": ingress}}, nil); err != nil {
		return err
	}
	// DNS, zone by zone
	target, edge := st.Tunnel+".cfargotunnel.com", s.edgeIPs(ctx)
	var zones []cfZone
	if err := cf(ctx, st.Token, "GET", "/zones?per_page=50", nil, &zones); err != nil {
		return err
	}
	var problems []string
	for _, z := range zones {
		var mine []string
		for _, h := range hosts {
			if zoneOf(h, st.Zones) == z.Name {
				mine = append(mine, h)
			}
		}
		var recs []cfRecord
		if err := cf(ctx, st.Token, "GET", "/zones/"+z.ID+"/dns_records?per_page=5000", nil, &recs); err != nil {
			return err
		}
		add, del, conflicts := dnsPlan(mine, recs, target, edge)
		for _, r := range del {
			if err := cf(ctx, st.Token, "DELETE", "/zones/"+z.ID+"/dns_records/"+r.ID, nil, nil); err != nil {
				return err
			}
		}
		for _, h := range add {
			if err := cf(ctx, st.Token, "POST", "/zones/"+z.ID+"/dns_records",
				cfRecord{Type: "CNAME", Name: h, Content: target, Proxied: true, Comment: "node-man tunnel"}, nil); err != nil {
				return err
			}
		}
		for _, h := range conflicts {
			problems = append(problems, h+" already has a DNS record: delete it in Cloudflare")
		}
	}
	for _, h := range hosts {
		if zoneOf(h, st.Zones) == "" {
			problems = append(problems, h+" is not in your Cloudflare domains")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

// applyCloudflared: the Deployment (and its token Secret) when on, gone when off.
func (s *Server) applyCloudflared(ctx context.Context, st cfState, on bool) error {
	if !on {
		u := &unstructured.Unstructured{}
		u.SetAPIVersion("apps/v1")
		u.SetKind("Deployment")
		u.SetName("cloudflared")
		u.SetNamespace(s.ns)
		return client.IgnoreNotFound(s.c.Delete(ctx, u))
	}
	labels := map[string]any{"app": "cloudflared"}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "cloudflared", "namespace": s.ns},
		"spec": map[string]any{
			"replicas": int64(2),
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{
				"metadata": map[string]any{"labels": labels},
				"spec": map[string]any{
					"affinity": map[string]any{"podAntiAffinity": map[string]any{"preferredDuringSchedulingIgnoredDuringExecution": []any{
						map[string]any{"weight": int64(100), "podAffinityTerm": map[string]any{
							"topologyKey": "kubernetes.io/hostname", "labelSelector": map[string]any{"matchLabels": labels}}}}}},
					"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": int64(65532)},
					"containers": []any{map[string]any{
						"name": "cloudflared", "image": cfImage,
						"args": []any{"tunnel", "--no-autoupdate", "--metrics", "0.0.0.0:2000", "run"},
						"env": []any{map[string]any{"name": "TUNNEL_TOKEN", "valueFrom": map[string]any{
							"secretKeyRef": map[string]any{"name": cfSecret, "key": "runToken"}}}},
						"readinessProbe": map[string]any{"httpGet": map[string]any{"path": "/ready", "port": int64(2000)}},
						"resources":      map[string]any{"requests": map[string]any{"cpu": "10m", "memory": "32Mi"}, "limits": map[string]any{"memory": "256Mi"}},
					}},
				},
			},
		},
	}}
	return s.c.Patch(ctx, u, client.Apply, client.FieldOwner("node-man-ui"), client.ForceOwnership)
}

// traefikForTunnel: in Cloudflare mode Traefik is not exposed on the servers (its Service is
// ClusterIP: the Cf-Connecting-Ip header cannot be faked by going around Cloudflare) and trusts
// X-Forwarded-For from pods (cloudflared). Changes go into k3s's HelmChartConfig traefik, the
// user's own values kept.
func (s *Server) traefikForTunnel(ctx context.Context, on bool) error {
	hc := &unstructured.Unstructured{}
	hc.SetAPIVersion("helm.cattle.io/v1")
	hc.SetKind("HelmChartConfig")
	err := s.c.Get(ctx, client.ObjectKey{Namespace: "kube-system", Name: "traefik"}, hc)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	exists := err == nil
	mark := hc.GetAnnotations()[ourTraefik]
	if !on && mark == "" {
		return nil
	}
	if !on && mark == "made" {
		return s.c.Delete(ctx, hc)
	}
	text, _, _ := unstructured.NestedString(hc.Object, "spec", "valuesContent")
	vals := map[string]any{}
	if err := yaml.Unmarshal([]byte(text), &vals); err != nil {
		return err
	}
	args, _ := vals["additionalArguments"].([]any)
	args = slices.DeleteFunc(args, func(a any) bool { return a == trustArg })
	svc, _ := vals["service"].(map[string]any)
	if svc == nil {
		svc = map[string]any{}
	}
	spec, _ := svc["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
	}
	a := hc.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	// the Service's own type and externalTrafficPolicy (not allowed on ClusterIP) are set aside
	// while the tunnel is on, and put back after
	if on && mark == "" {
		saved := map[string]any{}
		for _, k := range []string{"type", "externalTrafficPolicy"} {
			if v, ok := spec[k]; ok {
				saved[k] = v
			}
		}
		b, _ := json.Marshal(saved)
		a[savedTraefik] = string(b)
	}
	delete(spec, "type")
	delete(spec, "externalTrafficPolicy")
	delete(svc, "type") // not a key of this chart (an earlier node-man wrote it)
	if on {
		args = append(args, trustArg)
		spec["type"] = "ClusterIP"
	} else {
		saved := map[string]any{}
		json.Unmarshal([]byte(a[savedTraefik]), &saved)
		maps.Copy(spec, saved)
		delete(a, savedTraefik)
	}
	svc["spec"] = spec
	if len(spec) == 0 {
		delete(svc, "spec")
	}
	vals["additionalArguments"], vals["service"] = args, svc
	if len(args) == 0 {
		delete(vals, "additionalArguments")
	}
	if len(svc) == 0 {
		delete(vals, "service")
	}
	b, err := yaml.Marshal(vals)
	if err != nil {
		return err
	}
	unstructured.SetNestedField(hc.Object, string(b), "spec", "valuesContent")
	switch {
	case !on:
		delete(a, ourTraefik)
	case !exists:
		a[ourTraefik] = "made"
	case mark == "":
		a[ourTraefik] = "changed"
	}
	hc.SetAnnotations(a)
	if !exists {
		hc.SetName("traefik")
		hc.SetNamespace("kube-system")
		return s.c.Create(ctx, hc)
	}
	return s.c.Update(ctx, hc)
}

// tunnelLoop keeps the tunnel in step (Ingresses changed by hand, servers moved) every 2 minutes.
func (s *Server) tunnelLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.edge(ctx).Mode == "cloudflare" {
				if err := s.syncTunnel(ctx); err != nil {
					log.Printf("cloudflare tunnel: %v", err)
				}
			}
		}
	}
}

// tunnelHealth: the tunnel's state at Cloudflare (healthy, degraded, down, inactive).
func (s *Server) tunnelHealth(ctx context.Context, st cfState) string {
	var t struct{ Status string }
	if cf(ctx, st.Token, "GET", "/accounts/"+st.Account+"/cfd_tunnel/"+st.Tunnel, nil, &t) != nil {
		return ""
	}
	return t.Status
}

// local: an app kept off the public routers (not published).
func local(ing *networkingv1.Ingress) bool {
	c := ing.Spec.IngressClassName
	return c != nil && *c == privateClass
}
