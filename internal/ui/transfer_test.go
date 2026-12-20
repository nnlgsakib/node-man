package ui

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/operator"
)

// A whole transfer of a validator against a small stand-in for Kubernetes, where every step also
// runs once with its result lost (the dashboard died before saving). Never: a last copy or a
// switched volume while the node has a pod, or the old volume given up before the node runs on
// the new server.
func TestTransferSteps(t *testing.T) {
	ctx := context.Background()
	sch := runtime.NewScheme()
	clientgoscheme.AddToScheme(sch)
	v1.AddToScheme(sch)
	k, err := loadKind("nira")
	if err != nil {
		t.Fatal(err)
	}
	ch := k.Chain.DeepCopy()
	ch.Name, ch.Namespace = "net", "net"
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: "net", Name: name} }
	server := func(name, ip string) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeExternalIP, Address: ip}},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
	}
	val := &v1.Node{ObjectMeta: meta("val0"), Spec: v1.NodeSpec{Chain: "net", Role: "validator", Host: "a", Public: []string{"p2p"},
		Args: []string{"--p2p.external-address=203.0.113.1:26656"}}, Status: v1.NodeStatus{Phase: "Running"}}
	setTransfer(val, &transferRec{To: "b", From: "a", Phase: phaseCopy})
	one, sc := int32(1), "local-path"
	sts := &appsv1.StatefulSet{ObjectMeta: meta("val0"), Spec: appsv1.StatefulSetSpec{Replicas: &one}, Status: appsv1.StatefulSetStatus{Replicas: 1}}
	pv := func(name, claim string) *corev1.PersistentVolume {
		return &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PersistentVolumeSpec{StorageClassName: sc,
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimDelete, ClaimRef: &corev1.ObjectReference{Namespace: "net", Name: claim}}}
	}
	data := &corev1.PersistentVolumeClaim{ObjectMeta: meta("data-val0-0"), Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv-a", StorageClassName: &sc}}
	s := &Server{c: fake.NewClientBuilder().WithScheme(sch).WithObjects(ch, val, sts, data, pv("pv-a", "data-val0-0"),
		&corev1.Pod{ObjectMeta: meta("val0-0")}, server("a", "203.0.113.1"), server("b", "203.0.113.2")).Build()}
	get := func(o client.Object, name string) bool {
		return s.c.Get(ctx, client.ObjectKey{Namespace: "net", Name: name}, o) == nil
	}

	var n v1.Node
	var order []string
	slow := 0 // Kubernetes takes its time to stop the node
	for tick := range 60 {
		get(&n, "val0")
		rec := transferOf(&n)
		if rec == nil {
			break
		}
		if len(order) == 0 || order[len(order)-1] != rec.Phase {
			order = append(order, rec.Phase)
		}
		lost, lostRec := n.DeepCopy(), *rec
		s.transferStep(ctx, lost, &lostRec)
		s.transferTick(ctx, client.ObjectKeyFromObject(&n))

		var pod, p corev1.Pod
		running := get(&pod, "val0-0")
		if get(&p, "val0-transfer-final") && running && rec.Phase != phaseStart {
			t.Fatalf("tick %d: last copy while the node has a pod", tick)
		}
		var claim corev1.PersistentVolumeClaim
		if running && pod.Spec.NodeName != "b" && (!get(&claim, "data-val0-0") || claim.Spec.VolumeName != "pv-a") {
			t.Fatalf("tick %d: volume switched under a running node", tick)
		}
		var old corev1.PersistentVolume
		if get(&n, "val0"); rec.Phase == phaseSwap && transferOf(&n) != nil {
			s.c.Get(ctx, client.ObjectKey{Name: "pv-a"}, &old)
			if old.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimRetain {
				t.Fatalf("tick %d: the old volume is not kept while its claim goes", tick)
			}
		}

		// Kubernetes and the operator
		if _, stop := n.Annotations[operator.AnnStop]; stop {
			if slow++; slow > 3 && running {
				zero := int32(0)
				get(sts, "val0")
				sts.Spec.Replicas = &zero
				s.c.Update(ctx, sts)
				sts.Status.Replicas = 0
				s.c.Status().Update(ctx, sts)
				s.c.Delete(ctx, &pod)
				n.Status.Phase, n.Status.Held = "Held", operator.Moving
				s.c.Update(ctx, &n)
			}
		} else if rec := transferOf(&n); rec != nil && rec.Phase == phaseStart && !running {
			s.c.Create(ctx, &corev1.Pod{ObjectMeta: meta("val0-0"), Spec: corev1.PodSpec{NodeName: n.Spec.Host}})
			n.Status.Phase, n.Status.Held = "Running", ""
			s.c.Update(ctx, &n)
		}
		if get(&p, "val0-transfer") && p.Status.PodIP == "" {
			p.Status.PodIP, p.Status.Conditions = "10.0.0.1", []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
			s.c.Status().Update(ctx, &p)
		}
		for _, name := range []string{"val0-transfer-copy", "val0-transfer-final"} {
			if get(&p, name) && p.Status.Phase == "" {
				p.Status.Phase = corev1.PodSucceeded
				s.c.Status().Update(ctx, &p)
			}
		}
		if get(&claim, "val0-transfer") && claim.Spec.VolumeName == "" {
			claim.Spec.VolumeName = "pv-b"
			s.c.Create(ctx, pv("pv-b", "val0-transfer"))
			s.c.Update(ctx, &claim)
		}
		if get(&claim, "data-val0-0") && claim.Spec.VolumeName == "pv-b" {
			claim.Status.Phase = corev1.ClaimBound
			s.c.Status().Update(ctx, &claim)
		}
	}
	if got := strings.Join(order, " "); got != "copy final swap start" {
		t.Fatalf("phases: %s (%+v)", got, transferOf(&n))
	}
	get(&n, "val0")
	if n.Spec.Host != "b" || n.Spec.Args[0] != "--p2p.external-address=203.0.113.2:26656" || len(n.Annotations) != 0 {
		t.Fatalf("node after: %+v %v", n.Spec, n.Annotations)
	}
	var a, b corev1.PersistentVolume
	s.c.Get(ctx, client.ObjectKey{Name: "pv-a"}, &a)
	s.c.Get(ctx, client.ObjectKey{Name: "pv-b"}, &b)
	if a.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete || b.Spec.ClaimRef.Name != "data-val0-0" ||
		b.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
		t.Fatalf("volumes after: %+v %+v", a.Spec, b.Spec)
	}
	if get(&corev1.Secret{}, "val0-transfer") || get(&corev1.Pod{}, "val0-transfer") {
		t.Fatal("left over")
	}
}

// A validator waits while stopping it would halt the chain because another one is down.
func TestStopHalts(t *testing.T) {
	c := &v1.Chain{ObjectMeta: metav1.ObjectMeta{Name: "net"}, Spec: v1.ChainSpec{Roles: map[string]v1.Role{"validator": {Signer: true}, "rpc": {}}}}
	for phases, want := range map[string]string{
		"RRRR": "", "RDRR": "v1", "RRR": "", "R": "", // a small chain halts anyway: allowed
		"RDRRRRR": "", "RDDRRRR": "v1", "RDDR": "", // halted already
	} {
		var nodes []v1.Node
		for i, p := range phases {
			nodes = append(nodes, v1.Node{ObjectMeta: metav1.ObjectMeta{Name: "v" + string(rune('0'+i))},
				Spec: v1.NodeSpec{Chain: "net", Role: "validator"}, Status: v1.NodeStatus{Phase: map[rune]string{'R': "Running", 'D': "Down"}[p]}})
		}
		if got := stopHalts(c, &nodes[0], nodes); got != want {
			t.Errorf("%s: %q, want %q", phases, got, want)
		}
	}
	rpc := &v1.Node{Spec: v1.NodeSpec{Chain: "net", Role: "rpc"}, Status: v1.NodeStatus{Phase: "Running"}}
	if stopHalts(c, rpc, nil) != "" {
		t.Error("an rpc node never halts a chain")
	}
}
