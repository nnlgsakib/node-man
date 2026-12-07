package operator

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

func TestWatch(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) *metav1.Time { x := metav1.NewTime(now.Add(-d)); return &x }
	node := func(ns string, progress time.Duration) v1.Node {
		n := v1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: ns}}
		n.Status.ProgressAt = ago(progress)
		return n
	}
	nodes := []v1.Node{node("a", 10*time.Second), node("a", time.Hour), node("b", 5*time.Minute)}
	if got := pings("https://hc/{network}", nodes, now); strings.Join(got, " ") != "https://hc/a" {
		t.Fatalf("per network: %v", got)
	}
	if got := pings("https://hc/x", nodes, now); len(got) != 0 {
		t.Fatalf("one network halted, still pinged: %v", got)
	}
	if got := pings("https://hc/x", nodes[:1], now); len(got) != 1 {
		t.Fatalf("all moving, no ping: %v", got)
	}

	server := func(name string, ready corev1.ConditionStatus, since time.Duration) corev1.Node {
		return corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{
			{Type: corev1.NodeReady, Status: ready, LastTransitionTime: *ago(since)}}}}
	}
	got := serversDown([]corev1.Node{server("up", corev1.ConditionTrue, time.Hour), server("blip", corev1.ConditionUnknown, time.Minute),
		server("gone", corev1.ConditionUnknown, 10*time.Minute)}, now)
	if len(got) != 1 || !strings.Contains(got[0], "gone") {
		t.Fatalf("servers down: %v", got)
	}

	snap := func(age time.Duration) unstructured.Unstructured {
		return unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"creationTime": now.Add(-age).UTC().Format(time.RFC3339)}}}
	}
	if a := backupAlert(nil, now); !strings.HasPrefix(a, "no control-plane backups") {
		t.Fatalf("none: %q", a)
	}
	if a := backupAlert([]unstructured.Unstructured{snap(20 * time.Hour), snap(time.Hour)}, now); a != "" {
		t.Fatalf("fresh: %q", a)
	}
	if a := backupAlert([]unstructured.Unstructured{snap(13 * time.Hour)}, now); !strings.HasPrefix(a, "control-plane backup is old") {
		t.Fatalf("old: %q", a)
	}
}
