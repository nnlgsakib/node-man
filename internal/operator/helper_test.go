package operator

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHelperImage(t *testing.T) {
	sts := func(made bool, helper, chain string) *appsv1.StatefulSet {
		s := &appsv1.StatefulSet{}
		if made {
			s.CreationTimestamp = metav1.Now()
		}
		s.Spec.Template.Spec.InitContainers = []corev1.Container{{Name: "node-man", Image: helper}}
		s.Spec.Template.Spec.Containers = []corev1.Container{{Name: "node", Image: chain}}
		return s
	}
	cases := []struct {
		name string
		s    *appsv1.StatefulSet
		want string
	}{
		{"new node: node-man's", sts(false, "", ""), "nm:2"},
		{"node-man updated, chain same: kept (no restart)", sts(true, "nm:1", "nirad:1"), "nm:1"},
		{"chain upgrade: node-man's", sts(true, "nm:1", "nirad:0"), "nm:2"},
		{"same already", sts(true, "nm:2", "nirad:1"), "nm:2"},
	}
	for _, c := range cases {
		if got := helperImage(c.s, "nirad:1", "nm:2"); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
