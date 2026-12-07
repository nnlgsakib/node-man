package ui

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Public access: how the networks' public names (endpoints, explorer, faucet, dashboard) reach the
// cluster. ConfigMap node-man-edge:
//   - domain: DNS A records at the edge server, HTTPS with Let's Encrypt (the default);
//   - cloudflare: a Cloudflare Tunnel, no open ports, Cloudflare's certificates;
//   - test: plain HTTP on Port, for names without DNS (*.localhost, sslip.io).

const edgeMap = "node-man-edge"

type edgeConf struct {
	Mode string
	Port int // test: the public HTTP port of the edge
}

func (e edgeConf) plain() bool { return e.Mode == "test" }

// url: how the public reaches host; ws for WebSocket endpoints.
func (e edgeConf) url(host string, ws bool) string {
	if !e.plain() {
		if ws {
			return "wss://" + host
		}
		return "https://" + host
	}
	s := "http://"
	if ws {
		s = "ws://"
	}
	if e.Port != 0 && e.Port != 80 {
		return s + host + ":" + strconv.Itoa(e.Port)
	}
	return s + host
}

// annotate sets an Ingress's Traefik annotations for the mode; resolver only in domain mode.
func (e edgeConf) annotate(a map[string]string, letsEncrypt bool) {
	delete(a, certResolver)
	if e.plain() {
		a[entryPoints] = "web"
		return
	}
	a[entryPoints] = "websecure"
	if letsEncrypt && e.Mode == "domain" {
		a[certResolver] = "letsencrypt"
	}
}

func (s *Server) edge(ctx context.Context) edgeConf {
	var cm corev1.ConfigMap
	e := edgeConf{Mode: "domain"}
	if s.c.Get(ctx, client.ObjectKey{Namespace: s.ns, Name: edgeMap}, &cm) == nil {
		if m := cm.Data["mode"]; m != "" {
			e.Mode = m
		}
		e.Port, _ = strconv.Atoi(cm.Data["port"])
	}
	return e
}

// endpointURL: an endpoint's public URL.
func (s *Server) endpointURL(ctx context.Context, e v1.Endpoint) string {
	return s.edge(ctx).url(e.Host, strings.HasSuffix(e.Port, "-ws"))
}

func (s *Server) getEdge(w http.ResponseWriter, r *http.Request) {
	e := s.edge(r.Context())
	cf, _ := s.cloudflare(r.Context())
	reply(w, map[string]any{"mode": e.Mode, "port": e.Port, "cloudflare": cf.status()}, nil)
}

// setEdge: change the mode; every network's domain, explorer, faucet and the dashboard address are
// made again for it.
func (s *Server) setEdge(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string
		Port int
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	if s.a.open && in.Mode != "test" && s.dashboardHost(ctx) != "" {
		bad(w, "this dashboard runs without login (NODE_MAN_UI_NO_LOGIN): remove its address first, it never goes public")
		return
	}
	switch in.Mode {
	case "domain", "test":
	case "cloudflare":
		cf, err := s.cloudflare(ctx)
		if err != nil || cf.Tunnel == "" {
			bad(w, "connect Cloudflare first (API token)")
			return
		}
		if h := s.dashboardHost(ctx); h != "" && zoneOf(h, cf.Zones) == "" {
			bad(w, fmt.Sprintf("the dashboard address %s is not under your Cloudflare domains (%s): this page would be cut off. Set Dashboard address to a name under one of them first", h, strings.Join(cf.Zones, ", ")))
			return
		}
	default:
		bad(w, "mode: domain, cloudflare or test")
		return
	}
	if in.Port < 0 || in.Port > 65535 {
		bad(w, "port: 1 to 65535")
		return
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: s.ns, Name: edgeMap}}
	data := map[string]string{"mode": in.Mode, "port": strconv.Itoa(in.Port)}
	err := s.c.Get(ctx, client.ObjectKeyFromObject(cm), cm)
	switch {
	case apierrors.IsNotFound(err):
		cm.Data = data
		err = s.c.Create(ctx, cm)
	case err == nil:
		cm.Data = data
		err = s.c.Update(ctx, cm)
	}
	if err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, "ok", s.reapplyAll(ctx))
}

// reapplyAll makes every public name again for the current mode.
func (s *Server) reapplyAll(ctx context.Context) error {
	var cl v1.ChainList
	if err := s.c.List(ctx, &cl); err != nil {
		return err
	}
	for i := range cl.Items {
		c := &cl.Items[i]
		if d := c.Annotations[domainAnnot]; d != "" {
			le := c.Annotations[leAnnot] == "true" || (c.Spec.Ingress != nil && c.Spec.Ingress.Annotations[certResolver] != "")
			if err := s.applyDomain(ctx, c, d, le); err != nil {
				return fmt.Errorf("%s: %w", c.Namespace, err)
			}
		}
	}
	if h := s.dashboardHost(ctx); h != "" {
		if err := s.applyDashboardHost(ctx, h); err != nil {
			return err
		}
	}
	return s.syncTunnel(ctx)
}

// suggest: test names for a network: <net>.localhost (this machine: browsers resolve any
// *.localhost) and <net>.<edge IP>.sslip.io (any machine that reaches the edge: public wildcard DNS).
func (s *Server) suggest(w http.ResponseWriter, r *http.Request) {
	n := r.URL.Query().Get("net")
	out := map[string]string{"localhost": n + ".localhost"}
	if ips := s.edgeIPs(r.Context()); len(ips) > 0 {
		out["sslip"] = n + "." + strings.ReplaceAll(ips[0], ".", "-") + ".sslip.io"
	}
	reply(w, out, nil)
}

// edgeValues fills an app's (explorer, faucet) public settings for the mode: port (test: the
// edge's port), Let's Encrypt resolver (domain mode, when ticked), plain HTTP (test).
func (s *Server) edgeValues(ctx context.Context, letsEncrypt bool, port, resolver *string, plain *bool) {
	e := s.edge(ctx)
	*port, *resolver, *plain = "", "", e.plain()
	if e.plain() && e.Port != 0 && e.Port != 80 {
		*port = strconv.Itoa(e.Port)
	}
	if e.Mode == "domain" && letsEncrypt {
		*resolver = "letsencrypt"
	}
}

// proxyCount: proxies in front of an app adding X-Forwarded-For (Traefik; Cloudflare's too).
func (s *Server) proxyCount(ctx context.Context) int {
	if s.edge(ctx).Mode == "cloudflare" {
		return 2
	}
	return 1
}

// appURL: an app's public URL; port: its own public port, if not the default.
func appURL(host, port string, plain bool) string {
	u := "https://" + host
	if plain {
		u = "http://" + host
	}
	if port != "" {
		u += ":" + port
	}
	return u
}

// relayAnnot on a Node: its p2p is reached through a relay at server:port (a bootstrap node on a
// server without a public IP).
const relayAnnot = "node-man.io/relay"

// p2pPortsOn: host ports of server taken by public p2p (port: the chain kind's p2p port) and relays.
func (s *Server) p2pPortsOn(ctx context.Context, server, portName string, port int32) (map[int32]string, error) {
	var all v1.NodeList
	if err := s.c.List(ctx, &all); err != nil {
		return nil, err
	}
	used := map[int32]string{}
	for _, x := range all.Items {
		who := x.Namespace + "/" + x.Name
		if x.Spec.Host == server && slices.Contains(x.Spec.Public, portName) {
			used[port] = who // ponytail: assumes every kind's public p2p port is this one; read the other chain's port when kinds differ
		}
		if h, p, ok := strings.Cut(x.Annotations[relayAnnot], ":"); ok && h == server {
			n, _ := strconv.Atoi(p)
			used[int32(n)] = who
		}
	}
	return used, nil
}

// p2pAddr: how the internet reaches a bootstrap node: its server's public IP and p2p port, or
// its relay's. ok false: not a bootstrap node.
func (s *Server) p2pAddr(ctx context.Context, c *v1.Chain, n v1.Node, portName string) (ip string, port int32, via string, ok bool) {
	if h, p, found := strings.Cut(n.Annotations[relayAnnot], ":"); found {
		x, _ := strconv.Atoi(p)
		return s.serverIP(ctx, h), int32(x), h, true
	}
	if !slices.Contains(n.Spec.Public, portName) {
		return "", 0, "", false
	}
	for _, p := range c.Spec.Ports {
		if p.Name == portName {
			port = p.Port
		}
	}
	return s.serverIP(ctx, n.Spec.Host), port, "", true
}

// applyRelay: Deployment relay-<node> on the relay server, its host port forwarding to the node's
// Service. Owned by the Node: it goes with it; the node can move, the relay finds it by name.
func (s *Server) applyRelay(ctx context.Context, n *v1.Node, target int32) error {
	server, p, _ := strings.Cut(n.Annotations[relayAnnot], ":")
	port, _ := strconv.Atoi(p)
	labels := map[string]any{"app": "relay", "node-man.io/node": n.Name}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "relay-" + n.Name, "namespace": n.Namespace, "ownerReferences": []any{map[string]any{
			"apiVersion": v1.GroupVersion.String(), "kind": "Node", "name": n.Name, "uid": string(n.UID)}}},
		"spec": map[string]any{
			"replicas": int64(1), "strategy": map[string]any{"type": "Recreate"}, // the host port is one per server
			"selector": map[string]any{"matchLabels": labels},
			"template": map[string]any{
				"metadata": map[string]any{"labels": labels},
				"spec": map[string]any{
					"nodeSelector":    map[string]any{"kubernetes.io/hostname": server},
					"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": int64(65532)},
					"containers": []any{map[string]any{
						"name": "relay", "image": s.image,
						"args":      []any{"relay", fmt.Sprintf(":%d", port), fmt.Sprintf("%s.%s.svc:%d", n.Name, n.Namespace, target)},
						"ports":     []any{map[string]any{"containerPort": int64(port), "hostPort": int64(port), "protocol": "TCP"}},
						"resources": map[string]any{"requests": map[string]any{"cpu": "10m", "memory": "16Mi"}, "limits": map[string]any{"memory": "128Mi"}},
					}},
				},
			},
		},
	}}
	return s.c.Patch(ctx, u, client.Apply, client.FieldOwner("node-man-ui"), client.ForceOwnership)
}
