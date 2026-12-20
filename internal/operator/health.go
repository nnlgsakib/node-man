package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"text/template"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

const (
	defaultStuckAfter = 2 * time.Minute
	defaultDisk       = 85
)

// Alerter sends alert texts to a webhook: Body is a template over .Text (and the json function),
// e.g. Telegram {"chat_id":"<id>","text":{{json .Text}}}, Discord {"content":{{json .Text}}}.
type Alerter struct {
	URL  string
	Body *template.Template
	HTTP *http.Client
}

func NewAlerter(url, body string) (*Alerter, error) {
	if url == "" {
		return nil, nil
	}
	if body == "" {
		body = `{"text":{{json .Text}}}`
	}
	t, err := template.New("").Funcs(template.FuncMap{"json": func(v any) (string, error) {
		bz, err := json.Marshal(v)
		return string(bz), err
	}}).Parse(body)
	if err != nil {
		return nil, fmt.Errorf("alert body: %w", err)
	}
	return &Alerter{URL: url, Body: t, HTTP: &http.Client{Timeout: 10 * time.Second}}, nil
}

func (a *Alerter) Send(text string) error {
	var b bytes.Buffer
	if err := a.Body.Execute(&b, map[string]string{"Text": text}); err != nil {
		return err
	}
	resp, err := a.HTTP.Post(a.URL, "application/json", &b)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("alert webhook: %s", resp.Status)
	}
	return nil
}

// view is what the health check needs to know about the chain's other nodes.
type view struct {
	now        time.Time
	stuckAfter time.Duration
	disk       int
	// no node of the chain (not held) made progress within stuckAfter
	stalled bool
	// this node reports the stall (the first of them), so one alert goes out, not one per node
	reportStall bool
	// another node's progress value is higher (numeric progress only)
	behind bool
}

// maxSkewMs: a node's clock further off than this is alerted.
const maxSkewMs = 2000

func healthOf(c *v1.Chain) (string, time.Duration, int) {
	h := c.Spec.Health
	if h == nil {
		return "", 0, 0
	}
	after, disk := defaultStuckAfter, defaultDisk
	if h.StuckAfter != nil {
		after = h.StuckAfter.Duration
	}
	if h.DiskPercent > 0 {
		disk = int(h.DiskPercent)
	}
	return h.Progress, after, disk
}

// chainView: stall across the chain's nodes (n included, with its new status).
func chainView(c *v1.Chain, n *v1.Node, nodes []v1.Node, now time.Time) view {
	_, after, disk := healthOf(c)
	v := view{now: now, stuckAfter: after, disk: disk}
	if c.Spec.Health == nil {
		return v
	}
	own, ownErr := strconv.ParseFloat(n.Status.Progress, 64)
	first, seen, moving := "", false, false
	for _, o := range nodes {
		if o.Name == n.Name {
			o = *n
		}
		if o.Spec.Chain != c.Name || o.Status.Phase == "Held" || o.Status.ProgressAt == nil {
			continue
		}
		if p, err := strconv.ParseFloat(o.Status.Progress, 64); err == nil && ownErr == nil && p > own {
			v.behind = true
		}
		if now.Sub(o.Status.ProgressAt.Time) < after {
			moving = true
		}
		if !seen || o.Name < first {
			first, seen = o.Name, true
		}
	}
	v.stalled, v.reportStall = seen && !moving, !moving && first == n.Name
	return v
}

// stuck: running (not held), behind other nodes for stuckAfter, and not moving for stuckAfter. A
// node merely not moving is not stuck: the whole chain may be waiting (a stall), or have just
// resumed after one.
func stuck(n *v1.Node, v view) bool {
	s := n.Status
	return (s.Phase == "Running" || s.Phase == "Starting") && s.ProgressAt != nil && s.BehindSince != nil &&
		v.now.Sub(s.ProgressAt.Time) >= v.stuckAfter && v.now.Sub(s.BehindSince.Time) >= v.stuckAfter
}

// alerts firing for the node now. The texts stay the same while a condition lasts, so a change
// of the list is a change of state.
func alerts(c *v1.Chain, n *v1.Node, v view) []string {
	var out []string
	s := n.Status
	if s.Held != "" && s.Held != maintenance && s.Held != Moving {
		out = append(out, "held: "+s.Held)
	}
	if (s.Phase == "Down" || s.Phase == "Pending") && s.PhaseSince != nil && v.now.Sub(s.PhaseSince.Time) >= v.stuckAfter {
		out = append(out, "down: "+map[string]string{"Down": "node software not running", "Pending": "node unreachable"}[s.Phase])
	}
	if progress, _, _ := healthOf(c); progress != "" {
		switch {
		case v.stalled && v.reportStall:
			out = append(out, fmt.Sprintf("chain stalled: no node's %s has moved for %s", progress, v.stuckAfter))
		case !v.stalled && stuck(n, v):
			out = append(out, fmt.Sprintf("stuck: %s not moving at %s", progress, s.Progress))
		}
	}
	for _, r := range c.Spec.Alerts {
		if val, ok := s.Fields[r.Field]; ok && slices.Contains(r.Values, val) {
			out = append(out, r.Field+" = "+val)
		}
	}
	if d, err := strconv.Atoi(s.Fields["diskUsedPercent"]); err == nil && v.disk > 0 && d >= v.disk {
		out = append(out, fmt.Sprintf("disk over %d%% full", v.disk))
	}
	// consensus timestamps need correct clocks; the operator's server is the reference
	if ms, err := strconv.ParseInt(s.Fields["clockSkewMs"], 10, 64); err == nil && (ms > maxSkewMs || ms < -maxSkewMs) {
		out = append(out, fmt.Sprintf("clock off by more than %ds: turn on time sync (chrony) on its server", maxSkewMs/1000))
	}
	return out
}

// health tracks progress, restarts a stuck node when its role allows (never while the whole
// chain is stalled: a halted chain has its own recovery), and sends alert changes.
func (r *Reconciler) health(ctx context.Context, n *v1.Node, c *v1.Chain, nodes []v1.Node, oldPhase string) {
	now := time.Now()
	t := metav1.NewTime(now)
	if n.Status.Phase != oldPhase || n.Status.PhaseSince == nil {
		n.Status.PhaseSince = &t
	}
	if progress, _, _ := healthOf(c); progress != "" {
		if val, ok := n.Status.Fields[progress]; ok && (val != n.Status.Progress || n.Status.ProgressAt == nil) {
			n.Status.Progress, n.Status.ProgressAt = val, &t
		}
	}
	v := chainView(c, n, nodes, now)
	switch {
	case !v.behind:
		n.Status.BehindSince = nil
	case n.Status.BehindSince == nil:
		n.Status.BehindSince = &t
	}
	// What was sent, and when the node was restarted, are kept here: the cached status the next
	// reconcile reads can be older than the last write, and would send or restart twice.
	key := n.Namespace + "/" + n.Name
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sent == nil {
		r.sent, r.restarted = map[string][]string{}, map[string]time.Time{}
	}
	prev, known := r.sent[key]
	if !known {
		prev = n.Status.Alerts // after an operator restart
	}
	if _, ok := r.restarted[key]; !ok && n.Status.StuckRestartAt != nil {
		r.restarted[key] = n.Status.StuckRestartAt.Time
	}
	if last, ok := r.restarted[key]; ok {
		n.Status.StuckRestartAt = &metav1.Time{Time: last}
	}
	if stuck(n, v) && !v.stalled && c.Spec.Roles[n.Spec.Role].OnStuck == "restart" && now.Sub(r.restarted[key]) >= v.stuckAfter {
		r.restarted[key] = now
		r.post(ctx, n, "/restart", "")
		n.Status.StuckRestartAt = &t
		r.event(n, "Warning", "StuckRestart", "restarted: "+n.Status.Progress+" not moving")
	}
	cur := alerts(c, n, v)
	for _, a := range cur {
		if !slices.Contains(prev, a) {
			r.alert(ctx, n, "FIRING", a)
		}
	}
	for _, a := range prev {
		if !slices.Contains(cur, a) {
			r.alert(ctx, n, "RESOLVED", a)
		}
	}
	n.Status.Alerts, r.sent[key] = cur, cur
}

func (r *Reconciler) alert(ctx context.Context, n *v1.Node, state, text string) {
	kind := "Warning"
	if state == "RESOLVED" {
		kind = "Normal"
	}
	r.event(n, kind, "Alert", state+": "+text)
	r.send(ctx, fmt.Sprintf("[%s/%s] %s: %s", n.Namespace, n.Name, state, text))
}

// send: an alert text to the webhook, in the background, tried 3 times (a webhook hiccup must not
// lose a FIRING).
func (r *Reconciler) send(ctx context.Context, text string) {
	log.FromContext(ctx).Info("alert", "text", text)
	if r.Alerter == nil {
		return
	}
	go func() {
		var err error
		for i, wait := range []time.Duration{0, 5 * time.Second, 30 * time.Second} {
			time.Sleep(wait)
			if err = r.Alerter.Send(text); err == nil {
				return
			}
			log.FromContext(ctx).Error(err, "alert", "try", i+1, "text", text)
		}
	}()
}

func (r *Reconciler) event(n *v1.Node, kind, reason, msg string) {
	if r.Events != nil {
		r.Events.Event(n, kind, reason, msg)
	}
}
