package ui

import (
	"context"
	"maps"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

// What each thing on a server uses: every chain node, explorer part, faucet, node-man's own parts
// and Kubernetes'. From the same kubelet answer as the server totals; the last hour in memory.

// podStat: one pod in a kubelet's stats/summary.
type podStat struct {
	PodRef  struct{ Name, Namespace, UID string }
	CPU     struct{ UsageNanoCores float64 }
	Memory  struct{ WorkingSetBytes float64 }
	Network struct {
		Time             time.Time
		RxBytes, TxBytes float64
	}
	Ephemeral struct{ UsedBytes float64 } `json:"ephemeral-storage"`
}

type appID struct{ Namespace, Name, Server string }

type app struct {
	Namespace, Name, Server string
	Kind                    string  // node, explorer, faucet, node-man, system
	Role                    string  // of a chain node
	CPU, Mem                float64 // cores, bytes
	Disk                    float64 // bytes; -1: not known (yet)
	Rx, Tx                  float64 // bytes per second
	Trend                   *trend  `json:",omitempty"`
}

// trend: the last hour, one entry per sample in each list.
type trend struct {
	T             []int64
	CPU, Mem, Net []float64
}

type netCount struct {
	t      time.Time
	rx, tx float64
}

// workload: what a pod is, as a person names it.
func workload(p *corev1.Pod) (kind, name string) {
	l, node := p.Labels, p.Labels["node-man.io/node"]
	name = p.Name
	if len(p.OwnerReferences) > 0 {
		name = strings.TrimSuffix(p.OwnerReferences[0].Name, "-"+l["pod-template-hash"])
	}
	switch {
	case l["app"] == "node-man-transfer":
		return "node-man", l["node-man.io/transfer"] + " transfer"
	case l["app"] == "relay" && node != "":
		return "node-man", node + " relay"
	case node != "":
		return "node", node
	case strings.HasPrefix(l["app"], "explorer-"):
		return "explorer", l["app"]
	case l["app"] == "faucet":
		return "faucet", "faucet"
	case strings.HasPrefix(name, "node-man") || l["app"] == "cloudflared":
		return "node-man", name
	}
	return "system", name
}

// apps: the pods of one server's stats summed per workload. prev holds the network counters of the
// last round by pod; the new ones go into next.
func apps(server string, stats []podStat, pods map[string]*corev1.Pod, disk map[string]float64, prev, next map[string]netCount) map[appID]*app {
	out := map[appID]*app{}
	for _, st := range stats {
		p := pods[st.PodRef.Namespace+"/"+st.PodRef.Name]
		if p == nil || p.Status.Phase != corev1.PodRunning {
			continue
		}
		kind, name := workload(p)
		id := appID{p.Namespace, name, server}
		a := out[id]
		if a == nil {
			a = &app{Namespace: p.Namespace, Name: name, Server: server, Kind: kind, Role: p.Labels["node-man.io/role"]}
			out[id] = a
		}
		a.CPU += st.CPU.UsageNanoCores / 1e9
		a.Mem += st.Memory.WorkingSetBytes
		if a.Disk >= 0 {
			a.Disk += st.Ephemeral.UsedBytes
		}
		for _, v := range p.Spec.Volumes {
			if v.PersistentVolumeClaim == nil || a.Disk < 0 {
				continue
			}
			if d, ok := disk[p.Namespace+"/"+v.PersistentVolumeClaim.ClaimName]; ok {
				a.Disk += d
			} else {
				a.Disk = -1 // its data is not measured: better no number than a wrong one
			}
		}
		if p.Spec.HostNetwork { // the kubelet gives it the whole server's traffic
			continue
		}
		now := netCount{st.Network.Time, st.Network.RxBytes, st.Network.TxBytes}
		next[st.PodRef.UID] = now
		if was, ok := prev[st.PodRef.UID]; ok && now.rx >= was.rx && now.tx >= was.tx {
			if s := now.t.Sub(was.t).Seconds(); s > 0 {
				a.Rx += (now.rx - was.rx) / s
				a.Tx += (now.tx - was.tx) / s
			}
		}
	}
	return out
}

// keep: adds a round to the trends; what is gone for an hour is forgotten. Callers hold r.mu.
func (r *resources) keep(now map[appID]*app, t int64) {
	for id, a := range now {
		h := r.trends[id]
		if h == nil {
			h = &trend{}
			r.trends[id] = h
		}
		h.T, h.CPU, h.Mem, h.Net = append(h.T, t), append(h.CPU, round(a.CPU, 1e4)), append(h.Mem, round(a.Mem, 1)), append(h.Net, round(a.Rx+a.Tx, 1))
	}
	for id, h := range r.trends {
		i := sort.Search(len(h.T), func(i int) bool { return h.T[i] > t-3600 })
		h.T, h.CPU, h.Mem, h.Net = h.T[i:], h.CPU[i:], h.Mem[i:], h.Net[i:]
		if len(h.T) == 0 {
			delete(r.trends, id)
		}
	}
	r.apps = now
}

func round(v, by float64) float64 { return float64(int64(v*by+0.5)) / by }

// disks: how much each volume holds, every 10 minutes, new ones within a minute. Chain nodes measure
// their own (Node status); for the rest (the explorer's database) du runs in the pod. The kubelet
// cannot say it: k3s volumes are folders on the server's disk.
func (r *resources) disks(ctx context.Context, s *Server) {
	t := time.NewTicker(time.Minute)
	for i := 0; ; i++ {
		var pods corev1.PodList
		if s.c.List(ctx, &pods) == nil {
			got := map[string]float64{}
			if i%10 != 0 {
				r.mu.Lock()
				maps.Copy(got, r.volumes)
				r.mu.Unlock()
			}
			for i := range pods.Items {
				p := &pods.Items[i]
				if kind, _ := workload(p); kind != "node" && p.Labels["app"] != "node-man-transfer" && p.Status.Phase == corev1.PodRunning {
					s.du(ctx, p, got)
				}
			}
			r.mu.Lock()
			r.volumes = got
			r.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// du measures the volumes of p that got does not have yet.
func (s *Server) du(ctx context.Context, p *corev1.Pod, got map[string]float64) {
	for _, v := range p.Spec.Volumes {
		if v.PersistentVolumeClaim == nil {
			continue
		}
		if _, ok := got[p.Namespace+"/"+v.PersistentVolumeClaim.ClaimName]; ok {
			continue
		}
		for _, c := range p.Spec.Containers {
			for _, m := range c.VolumeMounts {
				if m.Name != v.Name {
					continue
				}
				out, err := s.execIn(ctx, p.Namespace, p.Name, c.Name, []string{"du", "-sk", m.MountPath})
				if f := strings.Fields(string(out)); err == nil && len(f) > 0 {
					if kb, err := strconv.ParseFloat(f[0], 64); err == nil {
						got[p.Namespace+"/"+v.PersistentVolumeClaim.ClaimName] = kb * 1024
					}
				}
			}
		}
	}
}

// nodeData: the chain data of every node, by its volume claim.
func nodeData(nodes []v1.Node, into map[string]float64) {
	for _, n := range nodes {
		if d, err := strconv.ParseFloat(n.Status.Fields["dataBytes"], 64); err == nil {
			into[n.Namespace+"/data-"+n.Name+"-0"] = d
		}
	}
}

// usageAll: everything that runs, with its last hour; per server also what none of it explains
// (Linux, the Kubernetes agent, container images).
func (s *Server) usageAll(w http.ResponseWriter, r *http.Request) {
	var chains v1.ChainList
	nets := map[string]bool{}
	s.c.List(r.Context(), &chains)
	for _, c := range chains.Items {
		nets[c.Namespace] = true
	}
	s.res.mu.Lock()
	defer s.res.mu.Unlock()
	out := []app{}
	rest := map[string]*app{}
	for name, u := range s.res.now {
		if u.Reporting {
			rest[name] = &app{Name: "server", Server: name, Kind: "system", CPU: u.CPU, Mem: u.Mem, Disk: u.Disk}
		}
	}
	for id, a := range s.res.apps {
		x := *a
		x.Trend = s.res.trends[id]
		if !nets[x.Namespace] {
			x.Namespace = ""
		}
		out = append(out, x)
		if t := rest[a.Server]; t != nil {
			t.CPU, t.Mem, t.Disk = max(0, t.CPU-a.CPU), max(0, t.Mem-a.Mem), max(0, t.Disk-max(0, a.Disk))
		}
	}
	for _, a := range rest {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.Server+"/"+a.Namespace+"/"+a.Name < b.Server+"/"+b.Namespace+"/"+b.Name
	})
	reply(w, out, nil)
}
