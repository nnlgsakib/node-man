package operator

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Target: rolling upgrades at once, at-height ones at the height, a Node image pins. Rollout: one
// outdated pod at a time, non-signers first, only while the rest is healthy and settled.
func TestUpgradesAndRollout(t *testing.T) {
	c := &v1.Chain{ObjectMeta: metav1.ObjectMeta{Name: "x"}, Spec: v1.ChainSpec{Image: "v1",
		Roles:    map[string]v1.Role{"validator": {Signer: true}, "rpc": {}},
		Upgrades: []v1.Upgrade{{Name: "u2", Image: "v2", Mode: "rolling"}, {Name: "h", Image: "v3", Mode: "at-height", Height: 150}}}}
	n := v1.Node{Spec: v1.NodeSpec{Chain: "x"}, Status: v1.NodeStatus{Progress: "100"}}
	if img, up := target(c, &n); img != "v2" || up.Name != "u2" {
		t.Fatal("rolling applies at once")
	}
	n.Status.Progress = "150"
	if img, _ := target(c, &n); img != "v3" {
		t.Fatal("at-height at the height")
	}
	n.Spec.Image = "pin"
	if img, up := target(c, &n); img != "pin" || up != nil {
		t.Fatal("node image pins")
	}

	node := func(name, role string) v1.Node {
		return v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.NodeSpec{Chain: "x", Role: role},
			Status: v1.NodeStatus{Phase: "Running", Outdated: true}}
	}
	nodes := []v1.Node{node("a-val", "validator"), node("b-val", "validator"), node("z-rpc", "rpc")}
	may := func(i int, settled bool) bool { return mayRoll(c, &nodes[i], nodes, settled) }
	if may(0, true) || may(1, true) || !may(2, true) {
		t.Fatal("rpc first")
	}
	if may(2, false) {
		t.Fatal("not before the last restart settled")
	}
	nodes[2].Status.Outdated, nodes[2].Status.Phase = false, "Starting" // restarted, coming up
	if may(0, true) {
		t.Fatal("waits while a node is not running")
	}
	nodes[2].Status.Phase = "Running"
	if !may(0, true) || may(1, true) {
		t.Fatal("then the first validator, alone")
	}
	nodes[2].Status.BehindSince = &metav1.Time{}
	if may(0, true) {
		t.Fatal("waits while a node catches up")
	}
	nodes[2].Status.BehindSince, nodes[2].Status.Phase = nil, "Held"
	if !may(0, true) {
		t.Fatal("a held node does not block")
	}
}
