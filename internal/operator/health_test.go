package operator

import (
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Stuck = behind the others and not moving, both for stuckAfter; a whole-chain stall is one alert
// from the first node; held, down, field rules and disk alert; a maintenance hold does not.
func TestAlerts(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) *metav1.Time { t := metav1.NewTime(now.Add(-d)); return &t }
	c := &v1.Chain{ObjectMeta: metav1.ObjectMeta{Name: "x"}, Spec: v1.ChainSpec{
		Health: &v1.Health{Progress: "height"},
		Alerts: []v1.AlertRule{{Field: "status", Values: []string{"jailed"}}}}}
	node := func(name, phase, progress string, progressed time.Duration) v1.Node {
		return v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1.NodeSpec{Chain: "x"},
			Status: v1.NodeStatus{Phase: phase, Progress: progress, ProgressAt: ago(progressed), PhaseSince: ago(time.Hour),
				Fields: map[string]string{"diskUsedPercent": "10"}}}
	}
	check := func(nodes []v1.Node, i int) []string {
		v := chainView(c, &nodes[i], nodes, now)
		return alerts(c, &nodes[i], v)
	}

	// b behind for 5 min, not moving: stuck
	nodes := []v1.Node{node("a", "Running", "9", time.Second), node("b", "Running", "7", 5*time.Minute), node("c", "Held", "1", time.Hour)}
	nodes[1].Status.BehindSince = ago(5 * time.Minute)
	if got := check(nodes, 1); len(got) != 1 || got[0] != "stuck: height not moving at 7" {
		t.Fatalf("stuck node: %v", got)
	}
	if !chainView(c, &nodes[1], nodes, now).behind {
		t.Fatal("b is behind a")
	}
	// just fell behind (the chain resumed after a stall): not yet
	nodes[1].Status.BehindSince = ago(time.Second)
	if got := check(nodes, 1); len(got) != 0 {
		t.Fatalf("resumed chain: %v", got)
	}
	// same height as the others, others seen moving later: the chain is stopping, not b
	nodes[0].Status.Progress, nodes[1].Status.BehindSince = "7", nil
	if got := check(nodes, 1); len(got) != 0 || chainView(c, &nodes[1], nodes, now).behind {
		t.Fatalf("level node: %v", got)
	}
	// nobody moved for 5 min: one stall alert, from the first node
	nodes[0].Status.ProgressAt = ago(5 * time.Minute)
	if got := check(nodes, 0); len(got) != 1 || !strings.HasPrefix(got[0], "chain stalled") {
		t.Fatalf("stall from the first node: %v", got)
	}
	if got := check(nodes, 1); len(got) != 0 {
		t.Fatalf("stall reported twice: %v", got)
	}

	h := node("h", "Held", "1", time.Hour)
	h.Status.Held = "exit code 3"
	h.Status.Fields = map[string]string{"status": "jailed", "diskUsedPercent": "91"}
	got := alerts(c, &h, view{now: now, stuckAfter: 2 * time.Minute, disk: 85})
	if strings.Join(got, "|") != "held: exit code 3|status = jailed|disk over 85% full" {
		t.Fatalf("held node: %v", got)
	}
	h.Status.Held, h.Status.Fields = maintenance, nil
	if got := alerts(c, &h, view{now: now, stuckAfter: 2 * time.Minute}); len(got) != 0 {
		t.Fatalf("maintenance hold alerted: %v", got)
	}
	d := node("d", "Pending", "1", time.Hour)
	if got := alerts(c, &d, view{now: now, stuckAfter: 2 * time.Minute}); len(got) != 1 || got[0] != "down: node unreachable" {
		t.Fatalf("unreachable node: %v", got)
	}
	for ms, n := range map[string]int{"1500": 0, "-2500": 1, "3000": 1} {
		h.Status.Fields = map[string]string{"clockSkewMs": ms}
		if got := alerts(c, &h, view{now: now, stuckAfter: 2 * time.Minute}); len(got) != n {
			t.Fatalf("skew %s ms: %v", ms, got)
		}
	}
}
