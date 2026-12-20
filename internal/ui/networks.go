package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/chains"
)

// A network is a namespace with a Chain: its nodes, keys, endpoints and explorer live there.
// Its kind (chains/<kind>) says how to make it and its explorer.
const kindAnnotation = "node-man.io/kind"

type kind struct {
	Name     string
	Chain    v1.Chain
	Explorer string // template, empty: none
	Join     string // join guide template (join.md), empty: none
	Faucet   string // faucet template (faucet.yaml), empty: none
	Net      struct {
		Generator struct {
			Image, Out, Admin, Genesis string
			AdminNote                  string `json:"adminNote"` // what the admin wallet gets, for the form
			Args, Keep                 []string
		}
		Profiles map[string]struct {
			Profile string
			ChainID string `json:"chainId"`
			Vars    map[string]string
		}
		Import    map[string]string // uploaded file name: path in the home
		PublicP2P struct {
			Port string
			Args []string
			Peer string
		} `json:"publicP2P"`
		Domain       struct{ Endpoints []v1.Endpoint }
		PrivateRoles []string `json:"privateRoles"`
		Symbol       string   `json:"symbol"`
		Join         joinConf
		StateSync    struct {
			Role, Port string
			Every      int64
		} `json:"stateSync"`
	}
}

func loadKind(name string) (*kind, error) {
	k := &kind{Name: name}
	b, err := fs.ReadFile(chains.FS, name+"/chain.yaml")
	if err != nil {
		return nil, fmt.Errorf("no chain kind %q", name)
	}
	if err := yaml.Unmarshal(b, &k.Chain); err != nil {
		return nil, err
	}
	if b, err := fs.ReadFile(chains.FS, name+"/network.yaml"); err == nil {
		if err := yaml.Unmarshal(b, &k.Net); err != nil {
			return nil, err
		}
	}
	if b, err := fs.ReadFile(chains.FS, name+"/faucet.yaml"); err == nil {
		k.Faucet = string(b)
	}
	if b, err := fs.ReadFile(chains.FS, name+"/join.md"); err == nil {
		k.Join = string(b)
	}
	if b, err := fs.ReadFile(chains.FS, name+"/explorer.yaml"); err == nil {
		k.Explorer = string(b)
	}
	return k, nil
}

func kindOf(c *v1.Chain) string {
	if k := c.Annotations[kindAnnotation]; k != "" {
		return k
	}
	return "nira" // ponytail: networks made before kinds; the only kind so far
}

func (s *Server) kinds(w http.ResponseWriter, r *http.Request) {
	dirs, _ := fs.ReadDir(chains.FS, ".")
	type out struct {
		Name      string
		Roles     []string
		Profiles  map[string]string // profile: default chain ID
		Explorer  bool
		Image     string
		AdminNote string
	}
	var res []out
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		k, err := loadKind(d.Name())
		if err != nil {
			reply(w, nil, err)
			return
		}
		o := out{Name: k.Name, Explorer: k.Explorer != "", Image: k.Chain.Spec.Image, AdminNote: k.Net.Generator.AdminNote, Profiles: map[string]string{}}
		for r := range k.Chain.Spec.Roles {
			o.Roles = append(o.Roles, r)
		}
		sort.Strings(o.Roles)
		for p, v := range k.Net.Profiles {
			o.Profiles[p] = v.ChainID
		}
		res = append(res, o)
	}
	reply(w, res, nil)
}

type nodeInfo struct {
	Name, Role, Host, Phase, Held, Image, PendingUpgrade, Storage string
	Height, Peers, ValidatorStatus                                string
	Hold, Outdated, CatchingUp                                    bool
	Restarts                                                      int32
	Alerts                                                        []string
	Fields                                                        map[string]string
	Since                                                         *metav1.Time
	Moving                                                        string // the server it is being moved to
}

func infoOf(n *v1.Node) nodeInfo {
	f := n.Status.Fields
	moving := ""
	if rec := transferOf(n); rec != nil {
		moving = rec.To
	}
	return nodeInfo{Moving: moving, Name: n.Name, Role: n.Spec.Role, Host: n.Spec.Host, Phase: n.Status.Phase, Held: n.Status.Held,
		Image: n.Status.Image, PendingUpgrade: n.Status.PendingUpgrade, Storage: n.Spec.Storage, Height: f["height"],
		Peers: f["peers"], ValidatorStatus: f["validatorStatus"], Hold: n.Spec.Hold, Outdated: n.Status.Outdated,
		CatchingUp: f["catchingUp"] == "true", Restarts: n.Status.Restarts, Alerts: n.Status.Alerts, Fields: f,
		Since: n.Status.PhaseSince}
}

type netSummary struct {
	Namespace, Chain, Kind, Image, ChainID string
	Nodes, Running, Alerts, Validators     int
	Height                                 int64
	Explorer                               bool
	Endpoints                              []v1.Endpoint
}

func summary(c *v1.Chain, nodes []v1.Node) netSummary {
	sm := netSummary{Namespace: c.Namespace, Chain: c.Name, Kind: kindOf(c), Image: c.Spec.Image,
		ChainID: c.Spec.Vars["chainId"], Endpoints: c.Spec.Endpoints}
	for _, n := range nodes {
		if n.Namespace != c.Namespace || n.Spec.Chain != c.Name {
			continue
		}
		sm.Nodes++
		if n.Status.Phase == "Running" {
			sm.Running++
		}
		if c.Spec.Roles[n.Spec.Role].Signer {
			sm.Validators++
		}
		sm.Alerts += len(n.Status.Alerts)
		if h, err := strconv.ParseInt(n.Status.Fields["height"], 10, 64); err == nil && h > sm.Height {
			sm.Height = h
		}
	}
	return sm
}

func (s *Server) networks(w http.ResponseWriter, r *http.Request) {
	var cs v1.ChainList
	var ns v1.NodeList
	if err := s.c.List(r.Context(), &cs); err != nil {
		reply(w, nil, err)
		return
	}
	if err := s.c.List(r.Context(), &ns); err != nil {
		reply(w, nil, err)
		return
	}
	out := []netSummary{}
	for i := range cs.Items {
		sm := summary(&cs.Items[i], ns.Items)
		sm.Explorer = s.hasExplorer(r, sm.Namespace)
		out = append(out, sm)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Namespace < out[b].Namespace })
	reply(w, out, nil)
}

// chainIn: the network's Chain (one per namespace).
func (s *Server) chainIn(r *http.Request, ns string) (*v1.Chain, error) {
	var cs v1.ChainList
	if err := s.c.List(r.Context(), &cs, client.InNamespace(ns)); err != nil {
		return nil, err
	}
	if len(cs.Items) == 0 {
		return nil, fmt.Errorf("no network %q", ns)
	}
	return &cs.Items[0], nil
}

func (s *Server) network(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	var nl v1.NodeList
	if err := s.c.List(r.Context(), &nl, client.InNamespace(ns)); err != nil {
		reply(w, nil, err)
		return
	}
	nodes := []nodeInfo{}
	for i := range nl.Items {
		nodes = append(nodes, infoOf(&nl.Items[i]))
	}
	sort.Slice(nodes, func(a, b int) bool { return nodes[a].Name < nodes[b].Name })
	var roles []string
	for r := range c.Spec.Roles {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	var ev corev1.EventList
	s.c.List(r.Context(), &ev, client.InNamespace(ns))
	sort.Slice(ev.Items, func(a, b int) bool { return evTime(&ev.Items[a]).After(evTime(&ev.Items[b])) })
	type event struct {
		Time                          time.Time
		Type, Object, Reason, Message string
	}
	events := []event{}
	for _, e := range ev.Items[:min(len(ev.Items), 40)] {
		events = append(events, event{evTime(&e), e.Type, e.InvolvedObject.Kind + "/" + e.InvolvedObject.Name, e.Reason, e.Message})
	}
	sm := summary(c, nl.Items)
	sm.Explorer = s.hasExplorer(r, ns)
	reply(w, map[string]any{"summary": sm, "roles": roles, "nodes": nodes, "events": events,
		"chain": map[string]any{"image": c.Spec.Image, "upgrades": c.Spec.Upgrades, "endpoints": c.Spec.Endpoints,
			"ingress": c.Spec.Ingress, "vars": c.Spec.Vars}}, nil)
}

func evTime(e *corev1.Event) time.Time {
	if !e.LastTimestamp.IsZero() {
		return e.LastTimestamp.Time
	}
	if !e.EventTime.IsZero() {
		return e.EventTime.Time
	}
	return e.CreationTimestamp.Time
}

// updateChain: the network's node software (image), its upgrades and its public endpoints. Each
// field given replaces the Chain's; node-man rolls the nodes (Rollout).
func (s *Server) updateChain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Image     *string
		Upgrades  *[]v1.Upgrade
		Endpoints *[]v1.Endpoint
		Ingress   *v1.Ingress
	}
	if !readJSON(w, r, &in) {
		return
	}
	c, err := s.chainIn(r, r.PathValue("ns"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	if in.Image != nil && *in.Image != "" {
		c.Spec.Image = *in.Image
	}
	if in.Upgrades != nil {
		c.Spec.Upgrades = *in.Upgrades
	}
	if in.Endpoints != nil {
		k, err := loadKind(kindOf(c))
		if err != nil {
			reply(w, nil, err)
			return
		}
		for _, e := range *in.Endpoints {
			if slices.Contains(k.Net.PrivateRoles, e.Role) {
				bad(w, fmt.Sprintf("%s: %s nodes run private APIs (debug, traces); serve public endpoints from another role", e.Name, e.Role))
				return
			}
		}
		c.Spec.Endpoints = *in.Endpoints
	}
	if in.Ingress != nil {
		c.Spec.Ingress = in.Ingress
		for _, v := range in.Ingress.Annotations {
			if v == c.Namespace+"-ratelimit@kubernetescrd" {
				if err := s.rateLimit(r.Context(), c.Namespace); err != nil {
					reply(w, nil, err)
					return
				}
			}
		}
	}
	reply(w, "ok", s.c.Update(r.Context(), c))
}

// rateLimit: Middleware <ns>-ratelimit for public endpoints, a chain of two per client IP: 20
// requests a second (bursts of 50), and at most 20 at once (open WebSockets count).
func (s *Server) rateLimit(ctx context.Context, ns string) error {
	// the client: the connection's address; behind Cloudflare the header its edge sets (Traefik is not reachable
	// around it there, so the header cannot be faked)
	src := map[string]any{"ipStrategy": map[string]any{"depth": int64(0)}}
	if s.edge(ctx).Mode == "cloudflare" {
		src = map[string]any{"requestHeaderName": "Cf-Connecting-Ip"}
	}
	mw := func(name string, spec map[string]any) error {
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "traefik.io/v1alpha1", "kind": "Middleware",
			"metadata": map[string]any{"name": name, "namespace": ns}, "spec": spec,
		}}
		return s.c.Patch(ctx, u, client.Apply, client.FieldOwner("node-man-ui"), client.ForceOwnership)
	}
	if err := mw("ratelimit-rate", map[string]any{"rateLimit": map[string]any{"average": int64(20), "burst": int64(50), "period": "1s", "sourceCriterion": src}}); err != nil {
		return err
	}
	if err := mw("ratelimit-open", map[string]any{"inFlightReq": map[string]any{"amount": int64(20), "sourceCriterion": src}}); err != nil {
		return err
	}
	return mw("ratelimit", map[string]any{"chain": map[string]any{"middlewares": []any{
		map[string]any{"name": "ratelimit-rate"}, map[string]any{"name": "ratelimit-open"}}}})
}

func (s *Server) addNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name, Role, Host, Storage, BootstrapFrom string
		Public                                   []string
		PublicP2P                                bool              // a bootstrap node: p2p open on the server's public IP
		RelayVia                                 string            // PublicP2P through this server's public IP instead (a relay)
		Keys                                     map[string]string // imported key files: name (the kind's import list): content
	}
	if !readJSON(w, r, &in) {
		return
	}
	ns := r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if errs := validation.IsDNS1123Label(in.Name); len(errs) > 0 {
		bad(w, "name: "+strings.Join(errs, ", "))
		return
	}
	if _, ok := c.Spec.Roles[in.Role]; !ok {
		bad(w, "unknown role "+in.Role)
		return
	}
	var host corev1.Node
	if err := s.c.Get(r.Context(), client.ObjectKey{Name: in.Host}, &host); err != nil {
		bad(w, "no server "+in.Host)
		return
	}
	if c.Spec.Roles[in.Role].Signer {
		var nl v1.NodeList
		if err := s.c.List(r.Context(), &nl, client.InNamespace(ns)); err != nil {
			reply(w, nil, err)
			return
		}
		hosts := []string{in.Host}
		for _, x := range nl.Items {
			if c.Spec.Roles[x.Spec.Role].Signer {
				hosts = append(hosts, x.Spec.Host)
			}
		}
		if why := spread(hosts); why != "" && !s.spreadFree(r.Context(), ns) {
			bad(w, why)
			return
		}
	}
	n := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: in.Name, Namespace: ns},
		Spec: v1.NodeSpec{Chain: c.Name, Role: in.Role, Host: in.Host, Storage: in.Storage, Public: in.Public}}
	if n.Spec.Bootstrap, err = s.bootstrapOf(r.Context(), ns, in.BootstrapFrom); err != nil {
		bad(w, err.Error())
		return
	}
	k, err := loadKind(kindOf(c))
	if err != nil {
		reply(w, nil, err)
		return
	}
	if in.Role == k.Net.Join.Role && len(in.Keys) == 0 {
		if err := s.optionalProbes(r.Context(), c, k); err != nil {
			reply(w, nil, err)
			return
		}
	}
	var relayTo int32 // the node's p2p port, for its relay
	if in.PublicP2P {
		pp := k.Net.PublicP2P
		i := slices.IndexFunc(c.Spec.Ports, func(p v1.Port) bool { return p.Name == pp.Port })
		if pp.Port == "" || i < 0 {
			bad(w, "this chain kind has no public p2p")
			return
		}
		port := c.Spec.Ports[i].Port
		edge := in.Host
		if in.RelayVia != "" {
			var x corev1.Node
			if err := s.c.Get(r.Context(), client.ObjectKey{Name: in.RelayVia}, &x); err != nil {
				bad(w, "no server "+in.RelayVia)
				return
			}
			edge = in.RelayVia
		}
		used, err := s.p2pPortsOn(r.Context(), edge, pp.Port, port)
		if err != nil {
			reply(w, nil, err)
			return
		}
		hostPort := port
		if in.RelayVia == "" {
			if who := used[port]; who != "" {
				bad(w, fmt.Sprintf("%s already has a public p2p node (%s) on port %d: pick another server, or relay through one", edge, who, port))
				return
			}
			n.Spec.Public = append(n.Spec.Public, pp.Port)
		} else {
			for used[hostPort] != "" {
				hostPort++
			}
			n.Annotations = map[string]string{relayAnnot: fmt.Sprintf("%s:%d", edge, hostPort)}
			relayTo = port
		}
		ip := s.serverIP(r.Context(), edge)
		for _, a := range pp.Args {
			arg, err := render(a, map[string]any{"IP": ip, "Port": hostPort})
			if err != nil {
				reply(w, nil, err)
				return
			}
			n.Spec.Args = append(n.Spec.Args, arg)
		}
	}
	var keys *corev1.Secret
	if len(in.Keys) > 0 {
		files := map[string][]byte{}
		for name, content := range in.Keys {
			path, ok := k.Net.Import[name]
			if !ok {
				bad(w, fmt.Sprintf("unknown key file %s (expected: %s)", name, strings.Join(slices.Sorted(maps.Keys(k.Net.Import)), ", ")))
				return
			}
			if !json.Valid([]byte(content)) {
				bad(w, name+" is not valid JSON")
				return
			}
			files[path] = []byte(content)
		}
		b, err := tgz(files)
		if err != nil {
			reply(w, nil, err)
			return
		}
		keys = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: in.Name + "-keys", Namespace: ns,
			Labels: map[string]string{"node-man.io/imported": "true"}}, Data: map[string][]byte{"home.tgz": b}}
		if err := s.c.Create(r.Context(), keys); err != nil {
			reply(w, nil, fmt.Errorf("keys: %w", err))
			return
		}
		n.Spec.Keys = keys.Name
	}
	if err := s.c.Create(r.Context(), n); err != nil {
		if keys != nil {
			s.c.Delete(context.Background(), keys)
		}
		reply(w, nil, err)
		return
	}
	if in.RelayVia != "" {
		reply(w, "ok", s.applyRelay(r.Context(), n, relayTo))
		return
	}
	reply(w, "ok", nil)
}

// deleteNode: the Node goes (pod, service); its data volume too only with wipe=1. A keys
// Secret is never deleted here.
func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("ns"), r.PathValue("name")
	n := &v1.Node{}
	if err := s.c.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, n); err != nil {
		reply(w, nil, err)
		return
	}
	if why := transferBusy(n); why != "" {
		bad(w, why)
		return
	}
	rec := transferOf(n)
	if err := s.c.Delete(r.Context(), n); err != nil {
		reply(w, nil, err)
		return
	}
	if r.URL.Query().Get("wipe") == "1" {
		if rec != nil { // just moved: the volume on the old server too
			s.reclaim(r.Context(), rec.OldPV, corev1.PersistentVolumeReclaimDelete)
		}
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "data-" + name + "-0", Namespace: ns}}
		if err := s.c.Delete(r.Context(), pvc); err != nil && !apierrors.IsNotFound(err) {
			reply(w, nil, err)
			return
		}
	}
	reply(w, "ok", nil)
}

func (s *Server) nodeAction(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC().Format(time.RFC3339)
	patch, ok := map[string]any{
		"hold":    map[string]any{"spec": map[string]any{"hold": true}},
		"unhold":  map[string]any{"spec": map[string]any{"hold": false}},
		"restart": map[string]any{"metadata": map[string]any{"annotations": map[string]string{"node-man.io/restart": now}}},
		"release": map[string]any{"metadata": map[string]any{"annotations": map[string]string{"node-man.io/release": now}}},
	}[r.PathValue("action")]
	if !ok {
		bad(w, "actions: hold, unhold, restart, release")
		return
	}
	p, _ := json.Marshal(patch)
	n := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: r.PathValue("name"), Namespace: r.PathValue("ns")}}
	reply(w, "ok", s.c.Patch(r.Context(), n, client.RawPatch("application/merge-patch+json", p)))
}

// nodeLogs: the node software's output (?tail=N, &follow=1 streams it).
func (s *Server) nodeLogs(w http.ResponseWriter, r *http.Request) {
	tail, _ := strconv.ParseInt(r.URL.Query().Get("tail"), 10, 64)
	if tail <= 0 || tail > 5000 {
		tail = 300
	}
	opt := &corev1.PodLogOptions{Container: "node", TailLines: &tail, Follow: r.URL.Query().Get("follow") == "1"}
	rc, err := s.cs.CoreV1().Pods(r.PathValue("ns")).GetLogs(r.PathValue("name")+"-0", opt).Stream(r.Context())
	if err != nil {
		reply(w, nil, err)
		return
	}
	defer rc.Close()
	io.Copy(newStream(w), rc)
}

// deleteNetwork: the whole namespace (nodes, keys, data, explorer). Only a namespace holding a
// Chain, and only with ?confirm=<its name>.
func (s *Server) deleteNetwork(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	if _, err := s.chainIn(r, ns); err != nil {
		reply(w, nil, err)
		return
	}
	if r.URL.Query().Get("confirm") != ns || slices.Contains([]string{"default", "kube-system", s.ns}, ns) {
		bad(w, "confirm with the network's name")
		return
	}
	reply(w, "ok", s.c.Delete(r.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
}
