package ui

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nnlgsakib/node-man/internal/operator"
)

// Alerts (the operator's webhook and heartbeat, Secret node-man-alerts, read by the operator as
// env) and the control plane's backups (k3s etcd snapshots).

const alertsSecret = "node-man-alerts"

// alerts: which are set; URLs hold tokens, so they are write-only. The body is shown.
func (s *Server) alerts(w http.ResponseWriter, r *http.Request) {
	var sec corev1.Secret
	if err := s.c.Get(r.Context(), client.ObjectKey{Namespace: s.ns, Name: alertsSecret}, &sec); err != nil && !apierrors.IsNotFound(err) {
		reply(w, nil, err)
		return
	}
	reply(w, map[string]any{"url": len(sec.Data["NODE_MAN_ALERT_URL"]) > 0, "body": string(sec.Data["NODE_MAN_ALERT_BODY"]),
		"heartbeat": len(sec.Data["NODE_MAN_HEARTBEAT_URL"]) > 0, "backups": s.backups(r)}, nil)
}

// saveAlerts: empty URL fields keep the stored ones ("-" clears). The operator restarts to read them.
func (s *Server) saveAlerts(w http.ResponseWriter, r *http.Request) {
	var in struct{ URL, Body, Heartbeat string }
	if !readJSON(w, r, &in) {
		return
	}
	if _, err := operator.NewAlerter("https://x", in.Body); err != nil {
		bad(w, err.Error())
		return
	}
	_, err := s.saveEnv(r.Context(), alertsSecret, map[string]string{"NODE_MAN_ALERT_URL": in.URL, "NODE_MAN_ALERT_BODY": in.Body, "NODE_MAN_HEARTBEAT_URL": in.Heartbeat}, "NODE_MAN_ALERT_BODY")
	reply(w, "ok", err)
}

// saveEnv writes the operator's env Secret name: an empty value keeps the stored one, "-" clears
// it, keys in always are written even empty. Then the operator restarts to read it. Returns the
// Secret's data as saved.
func (s *Server) saveEnv(ctx context.Context, name string, vals map[string]string, always ...string) (map[string][]byte, error) {
	sec := corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: s.ns, Name: name}}
	err := s.c.Get(ctx, client.ObjectKeyFromObject(&sec), &sec)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	if sec.Data == nil {
		sec.Data = map[string][]byte{}
	}
	for key, v := range vals {
		switch v = strings.TrimSpace(v); {
		case v == "-":
			delete(sec.Data, key)
		case v != "" || slices.Contains(always, key):
			sec.Data[key] = []byte(v)
		}
	}
	if apierrors.IsNotFound(err) {
		err = s.c.Create(ctx, &sec)
	} else {
		err = s.c.Update(ctx, &sec)
	}
	if err != nil {
		return nil, err
	}
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: s.ns, Name: "node-man"}}
	p := []byte(fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"node-man.io/restartedAt":%q}}}}}`, time.Now().UTC().Format(time.RFC3339)))
	return sec.Data, s.c.Patch(ctx, d, client.RawPatch("application/merge-patch+json", p))
}

// testAlert sends a test text through the stored webhook.
func (s *Server) testAlert(w http.ResponseWriter, r *http.Request) {
	var sec corev1.Secret
	if err := s.c.Get(r.Context(), client.ObjectKey{Namespace: s.ns, Name: alertsSecret}, &sec); err != nil || len(sec.Data["NODE_MAN_ALERT_URL"]) == 0 {
		bad(w, "no alert webhook saved")
		return
	}
	a, err := operator.NewAlerter(string(sec.Data["NODE_MAN_ALERT_URL"]), string(sec.Data["NODE_MAN_ALERT_BODY"]))
	if err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, "sent", a.Send("[node-man] test alert from the dashboard"))
}

type backup struct {
	Name, Location, Error string
	Time                  time.Time
	Size                  string
}

// backups: the k3s etcd snapshots, newest first; nil if this cluster has none (sqlite, no schedule).
func (s *Server) backups(r *http.Request) []backup {
	l := &unstructured.UnstructuredList{}
	l.SetAPIVersion("k3s.cattle.io/v1")
	l.SetKind("ETCDSnapshotFileList")
	if s.c.List(r.Context(), l) != nil {
		return nil
	}
	var out []backup
	for _, it := range l.Items {
		str := func(f ...string) string { v, _, _ := unstructured.NestedString(it.Object, f...); return v }
		b := backup{Name: str("spec", "snapshotName"), Location: str("spec", "location"), Error: str("status", "error", "message"), Size: str("status", "size")}
		b.Time, _ = time.Parse(time.RFC3339, str("status", "creationTime"))
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}
