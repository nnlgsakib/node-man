package operator

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// Cluster-wide checks, once a minute: servers down, control-plane backups, and the heartbeat.
//
// The heartbeat is a dead-man switch for alerts that cannot come from here: if the control plane
// (and this operator on it) dies, or a chain halts, the pings stop and the outside service
// (healthchecks.io or alike) alerts. A URL with {network} gets one ping per network whose chain
// moves; without it, one ping while every network moves.

const (
	serverDownAfter = 3 * time.Minute
	backupMaxAge    = 12 * time.Hour
)

var etcdSnapshots = schema.GroupVersionKind{Group: "k3s.cattle.io", Version: "v1", Kind: "ETCDSnapshotFileList"}

type Watcher struct {
	R         *Reconciler
	Reader    client.Reader // uncached: lists every minute only
	Heartbeat string
	firing    map[string]bool
}

func (w *Watcher) Start(ctx context.Context) error {
	w.firing = map[string]bool{}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		w.once(ctx, time.Now())
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (w *Watcher) once(ctx context.Context, now time.Time) {
	lg := log.FromContext(ctx)
	var cur []string
	var servers corev1.NodeList
	if err := w.Reader.List(ctx, &servers); err != nil {
		lg.Error(err, "watch: servers")
	} else {
		cur = append(cur, serversDown(servers.Items, now)...)
	}
	snaps := &unstructured.UnstructuredList{}
	snaps.SetGroupVersionKind(etcdSnapshots)
	if err := w.Reader.List(ctx, snaps); err == nil {
		if a := backupAlert(snaps.Items, now); a != "" {
			cur = append(cur, a)
		}
	}
	for _, a := range cur {
		if !w.firing[a] {
			w.R.send(ctx, "[cluster] FIRING: "+a)
		}
	}
	for a := range w.firing {
		if !slices.Contains(cur, a) {
			w.R.send(ctx, "[cluster] RESOLVED: "+a)
		}
	}
	w.firing = map[string]bool{}
	for _, a := range cur {
		w.firing[a] = true
	}
	if w.Heartbeat != "" {
		var nodes v1.NodeList
		if err := w.Reader.List(ctx, &nodes); err != nil {
			lg.Error(err, "watch: nodes")
			return
		}
		for _, u := range pings(w.Heartbeat, nodes.Items, now) {
			w.ping(ctx, u)
		}
	}
}

// serversDown: a server not ready for serverDownAfter.
func serversDown(servers []corev1.Node, now time.Time) []string {
	var out []string
	for _, s := range servers {
		for _, c := range s.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status != corev1.ConditionTrue && now.Sub(c.LastTransitionTime.Time) >= serverDownAfter {
				out = append(out, "server "+s.Name+" down: its nodes are unreachable")
			}
		}
	}
	return out
}

// backupAlert: no k3s etcd snapshot, or the newest older than backupMaxAge.
func backupAlert(snaps []unstructured.Unstructured, now time.Time) string {
	var newest time.Time
	for _, s := range snaps {
		ct, _, _ := unstructured.NestedString(s.Object, "status", "creationTime")
		if t, err := time.Parse(time.RFC3339, ct); err == nil && t.After(newest) {
			newest = t
		}
	}
	switch {
	case newest.IsZero():
		return "no control-plane backups: start k3s with --cluster-init and an etcd snapshot schedule (guide 3.2)"
	case now.Sub(newest) > backupMaxAge:
		return fmt.Sprintf("control-plane backup is old: the newest is from %s", newest.UTC().Format(time.RFC3339))
	}
	return ""
}

// pings: the heartbeat URLs to call now. A network moves when one of its nodes made progress
// within the last two minutes.
func pings(url string, nodes []v1.Node, now time.Time) []string {
	moving := map[string]bool{}
	for _, n := range nodes {
		moving[n.Namespace] = moving[n.Namespace] || (n.Status.ProgressAt != nil && now.Sub(n.Status.ProgressAt.Time) < 2*time.Minute)
	}
	var out []string
	all := len(moving) > 0
	for _, ns := range slices.Sorted(maps.Keys(moving)) {
		all = all && moving[ns]
		if moving[ns] && strings.Contains(url, "{network}") {
			out = append(out, strings.ReplaceAll(url, "{network}", ns))
		}
	}
	if all && !strings.Contains(url, "{network}") {
		out = append(out, url)
	}
	return out
}

func (w *Watcher) ping(ctx context.Context, url string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return
	}
	resp, err := w.R.HTTP.Do(req)
	if err != nil {
		log.FromContext(ctx).Error(err, "heartbeat")
		return
	}
	resp.Body.Close()
}
