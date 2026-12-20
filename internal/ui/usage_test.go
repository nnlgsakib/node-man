package ui

import (
	"encoding/json"
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// As a kubelet writes it (shortened): a chain node, the explorer's database, a tunnel on the
// server's own network.
const summaryJSON = `[
 {"podRef":{"name":"val0-0","namespace":"testnet","uid":"u1"},"cpu":{"usageNanoCores":1500000000},"memory":{"workingSetBytes":2000},
  "network":{"time":"2026-12-20T10:00:%sZ","name":"eth0","rxBytes":%s,"txBytes":500},"ephemeral-storage":{"usedBytes":7}},
 {"podRef":{"name":"explorer-db-0","namespace":"testnet","uid":"u2"},"cpu":{"usageNanoCores":250000000},"memory":{"workingSetBytes":900},
  "network":{"time":"2026-12-20T10:00:00Z","rxBytes":10,"txBytes":10},"ephemeral-storage":{"usedBytes":3}},
 {"podRef":{"name":"lb","namespace":"kube-system","uid":"u3"},"cpu":{"usageNanoCores":1},"memory":{"workingSetBytes":1},"network":{"rxBytes":999999,"txBytes":999999}},
 {"podRef":{"name":"gone","namespace":"testnet","uid":"u4"},"cpu":{"usageNanoCores":9000000000}}]`

func pod(ns, name string, labels map[string]string, owner, claim string) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	if owner != "" {
		p.OwnerReferences = []metav1.OwnerReference{{Name: owner}}
	}
	if claim != "" {
		p.Spec.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}}
	}
	return p
}

func TestApps(t *testing.T) {
	lb := pod("kube-system", "lb", nil, "svclb", "")
	lb.Spec.HostNetwork = true
	pods := map[string]*corev1.Pod{
		"testnet/val0-0":        pod("testnet", "val0-0", map[string]string{"node-man.io/node": "val0", "node-man.io/role": "validator"}, "val0", "data-val0-0"),
		"testnet/explorer-db-0": pod("testnet", "explorer-db-0", map[string]string{"app": "explorer-db"}, "explorer-db", "data-explorer-db-0"),
		"kube-system/lb":        lb,
	}
	round := func(sec, rx string, disk map[string]float64, prev map[string]netCount) (map[appID]*app, map[string]netCount) {
		var st []podStat
		if err := json.Unmarshal([]byte(fmt.Sprintf(summaryJSON, sec, rx)), &st); err != nil {
			t.Fatal(err)
		}
		next := map[string]netCount{}
		return apps("vps1", st, pods, disk, prev, next), next
	}
	disk := map[string]float64{}
	nodeData([]v1.Node{{ObjectMeta: metav1.ObjectMeta{Namespace: "testnet", Name: "val0"}, Status: v1.NodeStatus{Fields: map[string]string{"dataBytes": "100"}}}}, disk)
	first, counts := round("00", "1000", disk, nil)
	val := first[appID{"testnet", "val0", "vps1"}]
	if val == nil || val.Kind != "node" || val.Role != "validator" || val.CPU != 1.5 || val.Mem != 2000 || val.Disk != 107 || val.Rx != 0 {
		t.Fatalf("val0: %+v", val)
	}
	if db := first[appID{"testnet", "explorer-db", "vps1"}]; db == nil || db.Kind != "explorer" || db.Disk != -1 {
		t.Fatalf("a volume nobody measured must be unknown, not 0: %+v", db)
	}
	if len(first) != 3 {
		t.Fatalf("a pod that no longer exists was counted: %d", len(first))
	}
	second, _ := round("30", "4000", disk, counts)
	if val := second[appID{"testnet", "val0", "vps1"}]; val.Rx != 100 || val.Tx != 0 {
		t.Fatalf("3000 bytes in 30 s: %+v", val)
	}
	restarted, _ := round("30", "5", disk, counts)
	if val := restarted[appID{"testnet", "val0", "vps1"}]; val.Rx != 0 {
		t.Fatalf("a counter that started over: %+v", val)
	}
	if l := second[appID{"kube-system", "svclb", "vps1"}]; l.Kind != "system" || l.Rx != 0 {
		t.Fatalf("host network traffic is the server's: %+v", l)
	}
}

func TestWorkloadNames(t *testing.T) {
	for _, c := range []struct {
		p          *corev1.Pod
		kind, name string
	}{
		{pod("testnet", "faucet-5d9f-x1", map[string]string{"app": "faucet", "pod-template-hash": "5d9f"}, "faucet-5d9f", ""), "faucet", "faucet"},
		{pod("testnet", "explorer-backend-77b-q", map[string]string{"app": "explorer-backend", "pod-template-hash": "77b"}, "explorer-backend-77b", ""), "explorer", "explorer-backend"},
		{pod("testnet", "relay-seed0-1-2", map[string]string{"app": "relay", "node-man.io/node": "seed0"}, "relay-seed0-1", ""), "node-man", "seed0 relay"},
		{pod("node-man", "node-man-ui-6c-z", map[string]string{"app": "node-man-ui", "pod-template-hash": "6c"}, "node-man-ui-6c", ""), "node-man", "node-man-ui"},
		{pod("node-man", "cloudflared-6c-z", map[string]string{"app": "cloudflared", "pod-template-hash": "6c"}, "cloudflared-6c", ""), "node-man", "cloudflared"},
		{pod("kube-system", "coredns-1-2", map[string]string{"k8s-app": "kube-dns", "pod-template-hash": "1"}, "coredns-1", ""), "system", "coredns"},
	} {
		if k, n := workload(c.p); k != c.kind || n != c.name {
			t.Errorf("%s: %s %s", c.p.Name, k, n)
		}
	}
}

// An hour is kept; what has been gone for an hour is forgotten.
func TestTrends(t *testing.T) {
	r := &resources{trends: map[appID]*trend{}}
	a, b := appID{"n", "a", "s"}, appID{"n", "b", "s"}
	r.keep(map[appID]*app{a: {CPU: 1}, b: {CPU: 2}}, 10_000)
	for s := int64(30); s <= 4200; s += 30 {
		r.keep(map[appID]*app{a: {CPU: 1}}, 10_000+s)
	}
	if _, ok := r.trends[b]; ok || len(r.trends[a].T) != 120 || len(r.trends[a].Net) != 120 {
		t.Fatalf("b kept: %v, a: %d samples", ok, len(r.trends[a].T))
	}
}
