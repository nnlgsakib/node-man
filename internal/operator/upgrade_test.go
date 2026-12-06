package operator

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Rolling: one node at a time, non-signers first, only while the rest is healthy and the last
// switch settled. At-height: when the node's progress reaches the height. A Node image pins.
func TestUpgrades(t *testing.T) {
	c := &v1.Chain{ObjectMeta: metav1.ObjectMeta{Name: "x"}, Spec: v1.ChainSpec{Image: "v1",
		Roles:    map[string]v1.Role{"validator": {Signer: true}, "rpc": {}},
		Upgrades: []v1.Upgrade{{Name: "u2", Image: "v2", Mode: "rolling"}}}}
	node := func(name, role, img string) v1.Node {
		return v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.NodeSpec{Chain: "x", Role: role},
			Status: v1.NodeStatus{Phase: "Running", Image: img, Progress: "100"}}
	}
	nodes := []v1.Node{node("a-val", "validator", "v1"), node("b-val", "validator", "v1"), node("z-rpc", "rpc", "v1")}
	got := func(i int, settled bool) string { return image(c, &nodes[i], nodes, nodes[i].Status.Image, settled) }

	if got(0, true) != "v1" || got(1, true) != "v1" || got(2, true) != "v2" {
		t.Fatal("rpc first")
	}
	if got(2, false) != "v1" {
		t.Fatal("not before the last switch settled")
	}
	nodes[2].Status.Image, nodes[2].Status.Phase = "v2", "Starting" // switched, restarting
	if got(0, true) != "v1" {
		t.Fatal("waits while a node is not running")
	}
	nodes[2].Status.Phase = "Running"
	if got(0, true) != "v2" || got(1, true) != "v1" {
		t.Fatal("then the first validator, alone")
	}
	nodes[1].Status.Phase = "Held"
	if got(1, false) != "v2" {
		t.Fatal("a held node switches at once")
	}
	if n := (v1.Node{Spec: v1.NodeSpec{Chain: "x", Image: "pin"}}); image(c, &n, nodes, "v1", false) != "pin" {
		t.Fatal("node image pins")
	}
	if image(c, &nodes[0], nodes, "", false) != "v2" {
		t.Fatal("a new node starts on the target")
	}

	c.Spec.Upgrades = []v1.Upgrade{{Name: "h", Image: "v3", Mode: "at-height", Height: 150}}
	if got(0, false) != "v1" {
		t.Fatal("at-height: not before the height")
	}
	nodes[0].Status.Progress = "150"
	if got(0, false) != "v3" {
		t.Fatal("at-height: at the height, at once")
	}
}
