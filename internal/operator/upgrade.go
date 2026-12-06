package operator

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// target: the image the chain gives this node now (a Node image pins it), and the upgrade that
// image comes from (nil: the chain's image). Rolling upgrades apply at once, at-height ones when
// the node's progress reaches their height; the last that applies wins.
func target(c *v1.Chain, n *v1.Node) (string, *v1.Upgrade) {
	if n.Spec.Image != "" {
		return n.Spec.Image, nil
	}
	img, up := c.Spec.Image, (*v1.Upgrade)(nil)
	p, err := strconv.ParseInt(n.Status.Progress, 10, 64)
	for i, u := range c.Spec.Upgrades {
		if u.Mode == "rolling" || (err == nil && p >= u.Height) {
			img, up = u.Image, &c.Spec.Upgrades[i]
		}
	}
	return img, up
}

// rollout restarts the node's pod when it runs an older pod template (new image, new node-man,
// changed settings). At once when the node is held or down anyway, or when an at-height upgrade
// is due (the chain has halted there); otherwise when mayRoll lets it. It also sets the status:
// the image the pod runs, whether it is outdated, and the upgrade it still waits for.
func (r *Reconciler) rollout(ctx context.Context, n *v1.Node, c *v1.Chain, nodes []v1.Node) error {
	var sts appsv1.StatefulSet
	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: n.Name}, &sts); err != nil {
		return client.IgnoreNotFound(err)
	}
	if err := r.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: n.Name + "-0"}, &pod); err != nil {
		return client.IgnoreNotFound(err)
	}
	for _, ct := range pod.Spec.Containers {
		if ct.Name == "node" {
			n.Status.Image = ct.Image
		}
	}
	rev := sts.Status.UpdateRevision
	n.Status.Outdated = rev != "" && pod.Labels[appsv1.ControllerRevisionHashLabelKey] != rev && pod.DeletionTimestamp == nil
	want, up := target(c, n)
	n.Status.PendingUpgrade = ""
	if up != nil && n.Status.Image != want {
		n.Status.PendingUpgrade = up.Name
	}
	if !n.Status.Outdated {
		return nil
	}
	_, settle, _ := healthOf(c)
	key := c.Namespace + "/" + c.Name
	r.mu.Lock()
	defer r.mu.Unlock()
	now := n.Status.Phase == "Held" || n.Status.Phase == "Down" || (up != nil && up.Mode == "at-height" && n.Status.Image != want)
	last := r.rolled[key]
	if last.Before(r.started) {
		last = r.started
	}
	if !now && !mayRoll(c, n, nodes, time.Since(last) >= max(settle, time.Minute)) {
		return nil
	}
	if r.rolled == nil {
		r.rolled = map[string]time.Time{}
	}
	r.rolled[key] = time.Now()
	r.event(n, "Normal", "Rollout", "restarting the pod on its new template (image "+want+")")
	n.Status.Outdated = false
	return client.IgnoreNotFound(r.Delete(ctx, &pod))
}

// mayRoll: whether the node's outdated pod may restart now. One node of the chain at a time: the
// first waiting (non-signers first, then by name), only while every other node (not held) is
// running and not behind, and once the last restart has settled (a node just restarted can still
// look healthy for a poll or two). A node that is down blocks this: with a validator down,
// restarting another can stop the chain. Hold the dead node to let the rollout go on.
func mayRoll(c *v1.Chain, n *v1.Node, nodes []v1.Node, settled bool) bool {
	if !settled {
		return false
	}
	signer := func(o *v1.Node) bool { return c.Spec.Roles[o.Spec.Role].Signer }
	var waiting []*v1.Node
	for i := range nodes {
		o := &nodes[i]
		if o.Name == n.Name {
			o = n
		}
		if o.Spec.Chain != c.Name || o.Status.Phase == "Held" {
			continue
		}
		if o.Status.Outdated {
			waiting = append(waiting, o)
		}
		if o.Name != n.Name && (o.Status.Phase != "Running" || o.Status.BehindSince != nil) {
			return false
		}
	}
	slices.SortFunc(waiting, func(a, b *v1.Node) int {
		if sa, sb := signer(a), signer(b); sa != sb {
			if sa {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return len(waiting) > 0 && waiting[0].Name == n.Name
}
