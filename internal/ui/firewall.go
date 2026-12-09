package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Firewall of a server, from the dashboard: its public ports (HTTPS, chain p2p and relays, SSH)
// open or closed. Closed ports are dropped in the raw table's PREROUTING, on the public
// interface: before Kubernetes' DNAT, so host ports (p2p, relays, the HTTPS entrance) close too
// (an INPUT rule, ufw's, never sees them). Only these ports are ever touched: the cluster's own
// (WireGuard, kubelet, API) cannot be closed from here. A boot script keeps the rules.

const (
	fwAnnot = "node-man.io/firewall"
	fwImage = "busybox:1.37"
	p2pFrom = 26656 // public p2p and relays: 26656 up
	p2pTo   = 26755
	// iptables: the system's, or k3s's own (installs; the k3s image keeps it in /bin/aux)
	fwPath = "PATH=$PATH:/var/lib/rancher/k3s/data/current/bin:/var/lib/rancher/k3s/data/current/bin/aux:/bin/aux\n"
)

type fwRules struct {
	HTTPS, P2P bool   // open to everyone
	SSHFrom    string // "": SSH from anywhere; else only from this IP or CIDR
	SSHPort    int
}

func defaultRules() fwRules { return fwRules{HTTPS: true, P2P: true, SSHPort: 22} }

// firewallScript: what the server runs (in its own namespaces, as root).
func firewallScript(f fwRules) string {
	drops := []string{}
	if !f.HTTPS {
		drops = append(drops, "-p tcp -m multiport --dports 80,443 -j DROP")
	}
	if !f.P2P {
		drops = append(drops, fmt.Sprintf("-p tcp --dport %d:%d -j DROP", p2pFrom, p2pTo))
	}
	if f.SSHFrom != "" {
		drops = append(drops, fmt.Sprintf("-p tcp --dport %d ! -s %s -j DROP", f.SSHPort, f.SSHFrom))
	}
	rules := ""
	for _, d := range drops {
		v6 := "ip6tables -t raw -A NODE-MAN " + d + " 2>/dev/null || true\n"
		if strings.Contains(d, " -s ") { // SSH from an IPv4 source only: closed over IPv6
			v6 = fmt.Sprintf("ip6tables -t raw -A NODE-MAN -p tcp --dport %d -j DROP 2>/dev/null || true\n", f.SSHPort)
		}
		rules += "iptables -t raw -A NODE-MAN " + d + "\n" + v6
	}
	boot := "#!/bin/sh\n# made by node-man (Servers, Firewall): closed public ports of this server\n" +
		fwPath +
		"iface=$(ip route show default | awk '{print $5; exit}')\n" +
		"for t in iptables ip6tables; do\n" +
		"  $t -t raw -N NODE-MAN 2>/dev/null || $t -t raw -F NODE-MAN 2>/dev/null\n" +
		"  $t -t raw -C PREROUTING -i \"$iface\" -j NODE-MAN 2>/dev/null || $t -t raw -I PREROUTING -i \"$iface\" -j NODE-MAN 2>/dev/null\n" +
		"done\n" + rules + "iptables -t raw -S NODE-MAN >/dev/null\n"
	return "set -e\n" +
		"mkdir -p /usr/local/sbin\n" +
		"cat > /usr/local/sbin/node-man-firewall <<'NODEMAN'\n" + boot + "NODEMAN\n" +
		"chmod 755 /usr/local/sbin/node-man-firewall\n" +
		"/usr/local/sbin/node-man-firewall\n" +
		"if command -v systemctl >/dev/null && [ -d /etc/systemd/system ]; then\n" +
		"  printf '[Unit]\\nDescription=node-man firewall\\nAfter=network-online.target\\n[Service]\\nType=oneshot\\nExecStart=/usr/local/sbin/node-man-firewall\\n[Install]\\nWantedBy=multi-user.target\\n' > /etc/systemd/system/node-man-firewall.service\n" +
		"  systemctl daemon-reload && systemctl enable node-man-firewall >/dev/null 2>&1\n" +
		"else echo 'no systemd: the rules hold until the next reboot'; fi\n" +
		fwPath +
		"iptables -t raw -S NODE-MAN\n"
}

func (s *Server) firewallOf(ctx context.Context, name string) (fwRules, error) {
	var n corev1.Node
	if err := s.c.Get(ctx, client.ObjectKey{Name: name}, &n); err != nil {
		return fwRules{}, err
	}
	f := defaultRules()
	if a := n.Annotations[fwAnnot]; a != "" {
		json.Unmarshal([]byte(a), &f)
	}
	return f, nil
}

func (s *Server) firewall(w http.ResponseWriter, r *http.Request) {
	f, err := s.firewallOf(r.Context(), r.PathValue("name"))
	reply(w, map[string]any{"rules": f, "p2p": fmt.Sprintf("%d-%d", p2pFrom, p2pTo),
		"locked": []string{"WireGuard 51820/udp (cluster traffic)", "kubelet 10250 (the control plane)", "Kubernetes API 6443 (control plane servers)", "pod and service networks"}}, err)
}

func (s *Server) setFirewall(w http.ResponseWriter, r *http.Request) {
	var in fwRules
	if !readJSON(w, r, &in) {
		return
	}
	if in.SSHPort == 0 {
		in.SSHPort = 22
	}
	if in.SSHPort < 1 || in.SSHPort > 65535 {
		bad(w, "SSH port: 1 to 65535")
		return
	}
	if in.SSHFrom != "" {
		ip, _, err := net.ParseCIDR(in.SSHFrom)
		if err != nil {
			ip = net.ParseIP(in.SSHFrom)
		}
		if ip == nil || ip.To4() == nil {
			bad(w, "SSH from: an IPv4 address or a range like 203.0.113.0/24")
			return
		}
	}
	ctx, name := r.Context(), r.PathValue("name")
	var n corev1.Node
	if err := s.c.Get(ctx, client.ObjectKey{Name: name}, &n); err != nil {
		reply(w, nil, err)
		return
	}
	out, err := s.runOnServer(ctx, name, firewallScript(in))
	if err != nil {
		bad(w, fmt.Sprintf("%v: %s", err, out))
		return
	}
	b, _ := json.Marshal(in)
	p, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{fwAnnot: string(b)}}})
	reply(w, map[string]any{"log": out}, s.c.Patch(ctx, &n, client.RawPatch("application/merge-patch+json", p)))
}

// runOnServer: script run as root in the server's own namespaces (a privileged one-shot pod on
// it); its output.
func (s *Server) runOnServer(ctx context.Context, server, script string) (string, error) {
	yes, root := true, int64(0)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "host-", Namespace: s.ns, Labels: map[string]string{"app": "node-man-host"}},
		Spec: corev1.PodSpec{NodeName: server, RestartPolicy: corev1.RestartPolicyNever, HostPID: true, HostNetwork: true,
			Tolerations: []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			Containers: []corev1.Container{{Name: "run", Image: fwImage,
				Command:         []string{"nsenter", "-t", "1", "-m", "-u", "-n", "-i", "sh", "-c", script},
				SecurityContext: &corev1.SecurityContext{Privileged: &yes, RunAsUser: &root}}}},
	}
	out, err := s.runPod(ctx, pod)
	if err != nil {
		return out, fmt.Errorf("on %s: %w", server, err)
	}
	return out, nil
}

// runPod: a one-off pod; its output once it ends (5 minutes at most).
func (s *Server) runPod(ctx context.Context, pod *corev1.Pod) (string, error) {
	if err := s.c.Create(ctx, pod); err != nil {
		return "", err
	}
	defer s.c.Delete(context.Background(), pod)
	deadline := time.Now().Add(5 * time.Minute)
	for {
		if err := s.c.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
			return "", err
		}
		if p := pod.Status.Phase; p == corev1.PodSucceeded || p == corev1.PodFailed {
			b, _ := s.cs.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{}).DoRaw(ctx)
			if p == corev1.PodFailed {
				return string(b), fmt.Errorf("failed")
			}
			return string(b), nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("no answer in 5 minutes (%s)", pod.Status.Phase)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
