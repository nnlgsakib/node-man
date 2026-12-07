package operator

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/supervisor"
)

// Supervisor tokens are HMACs of the operator's key, so the operator never reads them back: it may
// write Secrets but not read any (validator keys live in Secrets too).
//
//	control:  HMAC(key, "control/<namespace>/<node>")   one node's endpoints
//	snapshot: HMAC(key, "snapshot/<namespace>/<chain>") snapshots between a chain's nodes
func (r *Reconciler) token(kind, namespace, name string) string {
	m := hmac.New(sha256.New, r.Key)
	fmt.Fprintf(m, "%s/%s/%s", kind, namespace, name)
	return hex.EncodeToString(m.Sum(nil))
}

// LoadKey reads the operator's key (Secret node-man-key in its namespace), making it the first time.
func LoadKey(ctx context.Context, c client.Client, reader client.Reader, namespace string) ([]byte, error) {
	var s corev1.Secret
	err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "node-man-key"}, &s)
	if err == nil {
		return s.Data["key"], nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	s = corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "node-man-key", Namespace: namespace}, Data: map[string][]byte{"key": key}}
	if err := c.Create(ctx, &s); err != nil {
		return nil, err
	}
	return key, nil
}

func authSecret(n *v1.Node) string { return n.Name + "-node-man-auth" }

// applyAuth writes the node's tokens by server-side apply: no read access needed.
func (r *Reconciler) applyAuth(ctx context.Context, n *v1.Node) error {
	owner := metav1ac.OwnerReference().WithAPIVersion(v1.GroupVersion.String()).WithKind("Node").
		WithName(n.Name).WithUID(n.UID).WithController(true).WithBlockOwnerDeletion(true)
	s := corev1ac.Secret(authSecret(n), n.Namespace).WithOwnerReferences(owner).WithStringData(map[string]string{
		"control":  r.token("control", n.Namespace, n.Name),
		"snapshot": r.token("snapshot", n.Namespace, n.Spec.Chain),
	})
	return r.Client.Apply(ctx, s, client.FieldOwner("node-man"), client.ForceOwnership)
}

// applyPolicy lets anyone reach the chain's ports, and only the operator and the chain's other
// nodes (snapshots) reach the supervisor's port.
func (r *Reconciler) applyPolicy(ctx context.Context, n *v1.Node, c *v1.Chain, labels map[string]string) error {
	np := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: n.Name, Namespace: n.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, np, func() error {
		var open []networkingv1.NetworkPolicyPort
		for _, p := range slices.Concat(c.Spec.Ports, guardPorts(c)) {
			port := intstr.FromInt32(p.Port)
			open = append(open, networkingv1.NetworkPolicyPort{Port: &port})
		}
		sup := intstr.FromInt32(supervisor.Port)
		np.Spec = networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: labels},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{Ports: open},
				{Ports: []networkingv1.NetworkPolicyPort{{Port: &sup}}, From: []networkingv1.NetworkPolicyPeer{
					{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": r.Namespace}},
						// the operator, and the dashboard (data export; it needs the token too)
						PodSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
							{Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"node-man", "node-man-ui"}}}}},
					{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"node-man.io/chain": c.Name}}},
				}},
			},
		}
		return controllerutil.SetControllerReference(n, np, r.Scheme())
	})
	return err
}

// supervisorDo: a request to the node's supervisor with its control token.
func (r *Reconciler) supervisorDo(n *v1.Node, method, path string, body string) (*http.Response, error) {
	req, err := http.NewRequest(method, supervisorURL(n)+path, stringsReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token("control", n.Namespace, n.Name))
	return r.HTTP.Do(req)
}
