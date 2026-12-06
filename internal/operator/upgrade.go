package operator

import (
	"cmp"
	"slices"
	"strconv"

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

// image: what the node's pod runs after this reconcile. cur is what it runs now ("" for a new
// node, which starts on the target). A rolling upgrade moves one node at a time: the first
// waiting node (non-signers first, then by name), and only while every other node of the chain
// (not held) is running and not behind, and the last switch is settled (a node just switched can
// still look healthy for a poll or two). At-height upgrades switch at once: those nodes have halted.
func image(c *v1.Chain, n *v1.Node, nodes []v1.Node, cur string, settled bool) string {
	want, up := target(c, n)
	if cur == "" || cur == want || up == nil || up.Mode != "rolling" || n.Status.Phase == "Held" {
		return want // new, nothing to do, at-height, or stopped anyway
	}
	if !settled {
		return cur // the last node switched has not shown yet how it runs
	}
	signer := func(o *v1.Node) bool { return c.Spec.Roles[o.Spec.Role].Signer }
	var waiting []*v1.Node
	for i := range nodes {
		o := &nodes[i]
		if o.Name == n.Name {
			o = n
		}
		if o.Spec.Chain != c.Name {
			continue
		}
		if w, _ := target(c, o); o.Status.Image != w && o.Status.Phase != "Held" {
			waiting = append(waiting, o)
		}
		if o.Name != n.Name && o.Status.Phase != "Held" && (o.Status.Phase != "Running" || o.Status.BehindSince != nil) {
			return cur // someone is down or catching up (maybe the last node upgraded)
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
	if len(waiting) > 0 && waiting[0].Name == n.Name {
		return want
	}
	return cur
}
