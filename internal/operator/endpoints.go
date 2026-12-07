package operator

import (
	"context"
	"strconv"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// endpoints makes each public endpoint of the chain: Service <chain>-<name> over the ready nodes
// of its role, and an Ingress for its host with TLS (the certificate comes from the chain's
// ingress annotations, e.g. Traefik's ACME resolver). Owned by the Chain, labelled with it: an
// endpoint removed from the Chain (or renamed by a new domain) loses its objects.
func (r *Reconciler) endpoints(ctx context.Context, c *v1.Chain) error {
	labels := map[string]string{"node-man.io/endpoint-of": c.Name}
	keep := map[string]bool{}
	for _, e := range c.Spec.Endpoints {
		port, target := portNumber(c, e.Port), portNumber(c, e.Port)
		for _, g := range c.Spec.Guards { // the public reaches nodes through the guard
			if g.Port == e.Port {
				target = g.Listen
			}
		}
		name := c.Name + "-" + e.Name
		keep[name] = true
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.Namespace}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
			svc.Labels = labels
			svc.Spec.Selector = map[string]string{"node-man.io/chain": c.Name, "node-man.io/role": e.Role}
			svc.Spec.Ports = []corev1.ServicePort{{Name: e.Port, Port: port, TargetPort: intstr.FromInt32(target)}}
			return controllerutil.SetControllerReference(c, svc, r.Scheme())
		}); err != nil {
			return err
		}
		ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.Namespace}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, ing, func() error {
			prefix := networkingv1.PathTypePrefix
			ing.Labels = labels
			ing.Annotations = nil
			if in := c.Spec.Ingress; in != nil {
				ing.Annotations = in.Annotations
				if in.ClassName != "" {
					ing.Spec.IngressClassName = &in.ClassName
				}
			}
			ing.Spec.TLS = []networkingv1.IngressTLS{{Hosts: []string{e.Host}}}
			if ing.Annotations["traefik.ingress.kubernetes.io/router.entrypoints"] == "web" { // plain HTTP (public access: test)
				ing.Spec.TLS = nil
			}
			ing.Spec.Rules = []networkingv1.IngressRule{{Host: e.Host, IngressRuleValue: networkingv1.IngressRuleValue{
				HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &prefix,
					Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: name,
						Port: networkingv1.ServiceBackendPort{Name: e.Port}}}}}}}}}
			return controllerutil.SetControllerReference(c, ing, r.Scheme())
		}); err != nil {
			return err
		}
	}
	var svcs corev1.ServiceList
	var ings networkingv1.IngressList
	for _, l := range []client.ObjectList{&svcs, &ings} {
		if err := r.List(ctx, l, client.InNamespace(c.Namespace), client.MatchingLabels(labels)); err != nil {
			return err
		}
	}
	var old []client.Object
	for i := range svcs.Items {
		old = append(old, &svcs.Items[i])
	}
	for i := range ings.Items {
		old = append(old, &ings.Items[i])
	}
	for _, o := range old {
		if !keep[o.GetName()] {
			if err := r.Delete(ctx, o); client.IgnoreNotFound(err) != nil {
				return err
			}
		}
	}
	return nil
}

// Per-node gauges on the operator's /metrics (port 8080), for Prometheus and Grafana: the same for
// every chain, whatever its node software exports.
var nodeGauges = func() map[string]*prometheus.GaugeVec {
	g := map[string]*prometheus.GaugeVec{}
	for name, help := range map[string]string{
		"up":       "1 if the node is Running",
		"held":     "1 if the node is held",
		"alerts":   "alerts firing for the node",
		"progress": "the chain's progress field (height), if numeric",
		"outdated": "1 if the pod waits for a restart on a newer pod template",
		"restarts": "restarts of the node software by the supervisor",
	} {
		g[name] = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "node_man_node_" + name, Help: help},
			[]string{"namespace", "chain", "node", "role"})
		metrics.Registry.MustRegister(g[name])
	}
	return g
}()

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func setGauges(n *v1.Node) {
	l := prometheus.Labels{"namespace": n.Namespace, "chain": n.Spec.Chain, "node": n.Name, "role": n.Spec.Role}
	s := n.Status
	nodeGauges["up"].With(l).Set(b2f(s.Phase == "Running"))
	nodeGauges["held"].With(l).Set(b2f(s.Held != ""))
	nodeGauges["alerts"].With(l).Set(float64(len(s.Alerts)))
	nodeGauges["outdated"].With(l).Set(b2f(s.Outdated))
	nodeGauges["restarts"].With(l).Set(float64(s.Restarts))
	if p, err := strconv.ParseFloat(s.Progress, 64); err == nil {
		nodeGauges["progress"].With(l).Set(p)
	}
}

func dropGauges(namespace, node string) {
	for _, g := range nodeGauges {
		g.DeletePartialMatch(prometheus.Labels{"namespace": namespace, "node": node})
	}
}

// guardPorts: the chain's guard ports (named <port>-g), on every node.
func guardPorts(c *v1.Chain) []v1.Port {
	var out []v1.Port
	for _, g := range c.Spec.Guards {
		out = append(out, v1.Port{Name: g.Port + "-g", Port: g.Listen})
	}
	return out
}

// portNumber: the number of the chain's port named name, 0 if none.
func portNumber(c *v1.Chain, name string) int32 {
	for _, p := range c.Spec.Ports {
		if p.Name == name {
			return p.Port
		}
	}
	return 0
}
