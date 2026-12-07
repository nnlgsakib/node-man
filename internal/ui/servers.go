package ui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Resource use per server, every 30 s, the last hour kept in memory (Grafana keeps the long
// history). CPU and memory from metrics-server (k3s has it), disk from the kubelet.
type sample struct {
	T              int64   // unix seconds
	CPU, Mem, Disk float64 // percent used
}

type usage struct{ CPU, Mem, Disk, DiskCap float64 }

type resources struct {
	mu   sync.Mutex
	hist map[string][]sample
	now  map[string]usage
}

func (r *resources) run(ctx context.Context, s *Server) {
	for t := time.NewTicker(30 * time.Second); ; {
		r.sample(ctx, s)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (r *resources) sample(ctx context.Context, s *Server) {
	var nodes corev1.NodeList
	if s.c.List(ctx, &nodes) != nil {
		return
	}
	now := map[string]usage{}
	var m struct {
		Items []struct {
			Metadata struct{ Name string }
			Usage    struct{ CPU, Memory string }
		}
	}
	if b, err := s.cs.RESTClient().Get().AbsPath("/apis/metrics.k8s.io/v1beta1/nodes").DoRaw(ctx); err == nil && json.Unmarshal(b, &m) == nil {
		for _, it := range m.Items {
			cpu, mem := resource.MustParse(it.Usage.CPU), resource.MustParse(it.Usage.Memory)
			now[it.Metadata.Name] = usage{CPU: cpu.AsApproximateFloat64(), Mem: mem.AsApproximateFloat64()}
		}
	}
	for _, n := range nodes.Items {
		var st struct {
			Node struct {
				Fs struct{ CapacityBytes, UsedBytes float64 }
			}
		}
		u := now[n.Name]
		if b, err := s.cs.CoreV1().RESTClient().Get().Resource("nodes").Name(n.Name).SubResource("proxy").Suffix("stats/summary").DoRaw(ctx); err == nil && json.Unmarshal(b, &st) == nil {
			u.Disk, u.DiskCap = st.Node.Fs.UsedBytes, st.Node.Fs.CapacityBytes
		}
		now[n.Name] = u
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
	for _, n := range nodes.Items {
		u := now[n.Name]
		cpu, mem := n.Status.Capacity.Cpu().AsApproximateFloat64(), n.Status.Capacity.Memory().AsApproximateFloat64()
		h := append(r.hist[n.Name], sample{T: time.Now().Unix(), CPU: pct(u.CPU, cpu), Mem: pct(u.Mem, mem), Disk: pct(u.Disk, u.DiskCap)})
		if len(h) > 120 {
			h = h[len(h)-120:]
		}
		r.hist[n.Name] = h
	}
}

func pct(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return float64(int(a/b*1000)) / 10
}

// slot: a node on a server, as the rack shows it.
type slot struct {
	Network, Name, Role, Phase string
	CatchingUp                 bool
	Alerts                     int
}

type serverInfo struct {
	Name, IP, PublicIP, OS, Version string
	Ready, Control, Cordoned        bool
	CPU, Mem, CPUUsed, MemUsed      float64
	Disk, DiskUsed                  float64
	Nodes                           []slot
	Pods                            int
	History                         []sample
}

func (s *Server) servers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var nodes corev1.NodeList
	var nm v1.NodeList
	var pods corev1.PodList
	if err := s.c.List(ctx, &nodes); err != nil {
		reply(w, nil, err)
		return
	}
	s.c.List(ctx, &nm)
	s.c.List(ctx, &pods)
	s.res.mu.Lock()
	defer s.res.mu.Unlock()
	out := []serverInfo{}
	for _, n := range nodes.Items {
		u := s.res.now[n.Name]
		i := serverInfo{Name: n.Name, OS: n.Status.NodeInfo.OSImage, Version: n.Status.NodeInfo.KubeletVersion,
			Cordoned: n.Spec.Unschedulable, CPU: n.Status.Capacity.Cpu().AsApproximateFloat64(),
			Mem: n.Status.Capacity.Memory().AsApproximateFloat64(), CPUUsed: u.CPU, MemUsed: u.Mem,
			Disk: u.DiskCap, DiskUsed: u.Disk, History: s.res.hist[n.Name]}
		_, i.Control = n.Labels["node-role.kubernetes.io/control-plane"]
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady {
				i.Ready = c.Status == corev1.ConditionTrue
			}
		}
		for _, a := range n.Status.Addresses {
			switch a.Type {
			case corev1.NodeInternalIP:
				i.IP = a.Address
			case corev1.NodeExternalIP:
				i.PublicIP = a.Address
			}
		}
		if ip := n.Annotations["k3s.io/external-ip"]; i.PublicIP == "" && ip != "" {
			i.PublicIP = ip
		}
		for _, x := range nm.Items {
			if x.Spec.Host == n.Name {
				i.Nodes = append(i.Nodes, slot{x.Namespace, x.Name, x.Spec.Role, x.Status.Phase, x.Status.Fields["catchingUp"] == "true", len(x.Status.Alerts)})
			}
		}
		sort.Slice(i.Nodes, func(a, b int) bool { return i.Nodes[a].Network+i.Nodes[a].Name < i.Nodes[b].Network+i.Nodes[b].Name })
		for _, p := range pods.Items {
			if p.Spec.NodeName == n.Name && p.Status.Phase == corev1.PodRunning {
				i.Pods++
			}
		}
		out = append(out, i)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	reply(w, out, nil)
}

func (s *Server) cordon(w http.ResponseWriter, r *http.Request) {
	var in struct{ On bool }
	if !readJSON(w, r, &in) {
		return
	}
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: r.PathValue("name")}}
	p, _ := json.Marshal(map[string]any{"spec": map[string]any{"unschedulable": in.On}})
	reply(w, "ok", s.c.Patch(r.Context(), n, client.RawPatch("application/merge-patch+json", p)))
}

// removeServer: only a server without nodes (their data lives there: delete or move them
// first). Cordons it, evicts its pods, removes it from the cluster. The k3s agent stays
// installed on the machine (k3s-agent-uninstall.sh there removes it).
func (s *Server) removeServer(w http.ResponseWriter, r *http.Request) {
	ctx, name := r.Context(), r.PathValue("name")
	var nm v1.NodeList
	if err := s.c.List(ctx, &nm); err != nil {
		reply(w, nil, err)
		return
	}
	for _, x := range nm.Items {
		if x.Spec.Host == name {
			bad(w, fmt.Sprintf("%s/%s runs on %s: delete it first", x.Namespace, x.Name, name))
			return
		}
	}
	var n corev1.Node
	if err := s.c.Get(ctx, client.ObjectKey{Name: name}, &n); err != nil {
		reply(w, nil, err)
		return
	}
	if _, ok := n.Labels["node-role.kubernetes.io/control-plane"]; ok {
		bad(w, "the control-plane server cannot be removed here")
		return
	}
	p, _ := json.Marshal(map[string]any{"spec": map[string]any{"unschedulable": true}})
	if err := s.c.Patch(ctx, &n, client.RawPatch("application/merge-patch+json", p)); err != nil {
		reply(w, nil, err)
		return
	}
	var pods corev1.PodList
	s.c.List(ctx, &pods, client.MatchingFields{"spec.nodeName": name})
	for _, p := range pods.Items {
		if len(p.OwnerReferences) > 0 && p.OwnerReferences[0].Kind == "DaemonSet" {
			continue
		}
		s.cs.CoreV1().Pods(p.Namespace).EvictV1(ctx, &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: p.Name, Namespace: p.Namespace}})
	}
	reply(w, "ok", s.c.Delete(ctx, &n))
}

// addServer: logs in over SSH (password or key, used for this only, never kept) and installs the
// k3s agent, which joins the cluster with the join token of Settings. Streams the install.
func (s *Server) addServer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name, Host, User, Password, Key, PublicIP string
		Port                                      int
	}
	if !readJSON(w, r, &in) {
		return
	}
	if errs := validation.IsDNS1123Label(in.Name); len(errs) > 0 {
		bad(w, "name: "+strings.Join(errs, ", "))
		return
	}
	url, token := s.a.get("serverURL"), s.a.get("joinToken")
	if url == "" || token == "" {
		bad(w, "set the cluster address and join token in Settings first")
		return
	}
	if in.Port == 0 {
		in.Port = 22
	}
	if in.User == "" {
		in.User = "root"
	}
	if in.PublicIP == "" {
		in.PublicIP = in.Host
	}
	var n corev1.Node
	if s.c.Get(r.Context(), client.ObjectKey{Name: in.Name}, &n) == nil {
		bad(w, "a server named "+in.Name+" exists")
		return
	}
	out := newStream(w)
	out.end(s.install(r.Context(), out, in.Name, in.Host, in.User, in.Password, in.Key, in.PublicIP, in.Port, url, token))
}

func (s *Server) install(ctx context.Context, out *stream, name, host, user, password, key, publicIP string, port int, url, token string) error {
	var am []ssh.AuthMethod
	if key != "" {
		signer, err := ssh.ParsePrivateKey([]byte(key))
		if err != nil {
			return fmt.Errorf("SSH key: %w", err)
		}
		am = append(am, ssh.PublicKeys(signer))
	}
	if password != "" {
		am = append(am, ssh.Password(password))
	}
	// ponytail: the host key is shown, not checked (first contact); check it against the provider's console.
	cfg := &ssh.ClientConfig{User: user, Auth: am, Timeout: 15 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			out.say("host key %s", ssh.FingerprintSHA256(k))
			return nil
		}}
	out.say("connecting to %s@%s:%d", user, host, port)
	cl, err := ssh.Dial("tcp", net.JoinHostPort(host, fmt.Sprint(port)), cfg)
	if err != nil {
		return err
	}
	defer cl.Close()
	script := fmt.Sprintf("set -e\ncommand -v curl >/dev/null || (apt-get update -qq && apt-get install -y -qq curl) || (dnf install -y curl)\n"+
		"curl -sfL https://get.k3s.io | K3S_URL=%q K3S_TOKEN=%q sh -s - agent --node-name %q --node-external-ip %q\n",
		url, token, name, publicIP)
	cmd := "sh -c \"$(echo " + base64.StdEncoding.EncodeToString([]byte(script)) + " | base64 -d)\""
	sess, err := cl.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdout, sess.Stderr = out, out
	if user != "root" { // sudo reads the password from stdin
		cmd = "sudo -S -p '' " + cmd
		sess.Stdin = strings.NewReader(password + "\n")
	}
	out.say("installing the k3s agent")
	if err := sess.Run(cmd); err != nil {
		return fmt.Errorf("install: %w", err)
	}
	out.say("waiting for %s to join", name)
	for range 60 {
		var n corev1.Node
		if s.c.Get(ctx, client.ObjectKey{Name: name}, &n) == nil {
			for _, c := range n.Status.Conditions {
				if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
					out.say("%s is ready", name)
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return fmt.Errorf("%s did not become ready in 5 minutes (firewall: 6443/tcp to the cluster, 51820/udp between servers)", name)
}

// Settings: how new servers join (the control plane's address and k3s join token, from
// /var/lib/rancher/k3s/server/node-token on it). The token is write-only here.
func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	reply(w, map[string]any{"serverURL": s.a.get("serverURL"), "joinToken": s.a.get("joinToken") != "", "dashboardHost": s.dashboardHost(r.Context())}, nil)
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in struct{ ServerURL, JoinToken string }
	if !readJSON(w, r, &in) {
		return
	}
	kv := map[string][]byte{"serverURL": []byte(strings.TrimSpace(in.ServerURL))}
	if in.JoinToken != "" {
		kv["joinToken"] = []byte(strings.TrimSpace(in.JoinToken))
	}
	s.a.mu.Lock()
	defer s.a.mu.Unlock()
	reply(w, "ok", s.a.save(r.Context(), kv))
}
