// Package operator turns each Node (with its Chain) into a StatefulSet, Service and config, keeps
// the chain's peer list, carries hold/release/restart to the node's supervisor and fills the
// Node status from the supervisor and the chain's probes.
package operator

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"text/template"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/supervisor"
)

const (
	poll = 15 * time.Second
	// Node annotations that ask for one action; removed once done.
	AnnRelease  = "node-man.io/release"
	AnnRestart  = "node-man.io/restart"
	maintenance = "maintenance"
	// AnnStop: the node has no pod at all while this is set (its last changes are being copied to
	// another server: internal/ui/transfer.go). Moving: how such a node is held.
	AnnStop = "node-man.io/stop"
	Moving  = "moving to another server"
)

type Reconciler struct {
	client.Client
	Image   string // node-man's own image (installs the supervisor into node pods)
	HTTP    *http.Client
	Alerter *Alerter             // nil: alerts only as Kubernetes events
	Events  record.EventRecorder // nil in tests
	// Key makes the supervisors' tokens (LoadKey); Namespace is the operator's own.
	Key       []byte
	Namespace string

	mu        sync.Mutex
	sent      map[string][]string  // alerts sent per node (namespace/name)
	restarted map[string]time.Time // last stuck restart per node
	rolled    map[string]time.Time // last pod restarted by rollout, per chain
	started   time.Time            // no rollout until every node's status is fresh
}

func (r *Reconciler) Setup(mgr ctrl.Manager) error {
	r.started = time.Now()
	return ctrl.NewControllerManagedBy(mgr).For(&v1.Node{}).
		Owns(&appsv1.StatefulSet{}).Owns(&corev1.Service{}).Owns(&corev1.ConfigMap{}).Owns(&networkingv1.NetworkPolicy{}).
		Watches(&v1.Chain{}, handler.EnqueueRequestsFromMapFunc(r.nodesOf)).
		Complete(r)
}

func (r *Reconciler) nodesOf(ctx context.Context, o client.Object) []reconcile.Request {
	var nodes v1.NodeList
	if err := r.List(ctx, &nodes, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	var out []reconcile.Request
	for _, n := range nodes.Items {
		if n.Spec.Chain == o.GetName() {
			out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&n)})
		}
	}
	return out
}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var n v1.Node
	if err := r.Get(ctx, req.NamespacedName, &n); err != nil {
		if apierrors.IsNotFound(err) {
			dropGauges(req.Namespace, req.Name)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var c v1.Chain
	if err := r.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: n.Spec.Chain}, &c); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		n.Status.Phase, n.Status.Held = "Pending", ""
		n.Status.Fields = map[string]string{"error": "chain " + n.Spec.Chain + " not found"}
		return ctrl.Result{RequeueAfter: poll}, r.Status().Update(ctx, &n)
	}
	var nodes v1.NodeList
	if err := r.List(ctx, &nodes, client.InNamespace(c.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.apply(ctx, &n, &c); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.endpoints(ctx, &c); err != nil {
		return ctrl.Result{}, err
	}
	peers, err := r.peers(ctx, &c, nodes.Items)
	if err != nil {
		return ctrl.Result{}, err
	}
	oldPhase := n.Status.Phase
	if _, stop := n.Annotations[AnnStop]; stop {
		n.Status.Phase, n.Status.Held = "Held", Moving
	} else {
		r.observe(ctx, &n, &c, peers)
	}
	r.health(ctx, &n, &c, nodes.Items, oldPhase)
	if err := r.rollout(ctx, &n, &c, nodes.Items); err != nil {
		return ctrl.Result{}, err
	}
	n.Status.Updated = metav1.Now()
	setGauges(&n)
	return ctrl.Result{RequeueAfter: poll}, client.IgnoreNotFound(r.Status().Update(ctx, &n))
}

func home(c *v1.Chain) string {
	if c.Spec.Home != "" {
		return c.Spec.Home
	}
	return "/data"
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// apply makes the node's ConfigMap, Service and StatefulSet match the Node and its Chain.
func (r *Reconciler) apply(ctx context.Context, n *v1.Node, c *v1.Chain) error {
	role := c.Spec.Roles[n.Spec.Role]
	cfg := supervisor.Config{Name: n.Name, Role: n.Spec.Role, Namespace: n.Namespace, Home: home(c),
		Vars: c.Spec.Vars, Init: c.Spec.Init, Identity: c.Spec.Identity, Genesis: c.Spec.Genesis,
		Start:         slices.Concat(c.Spec.Start, role.Args, n.Spec.Args),
		Files:         slices.Concat(c.Spec.Files, role.Files),
		HoldExitCodes: c.Spec.HoldExitCodes, Peers: c.Spec.Peers}
	for _, g := range c.Spec.Guards {
		cfg.Guards = append(cfg.Guards, supervisor.GuardConfig{Guard: g, Target: portNumber(c, g.Port)})
	}
	if sn := c.Spec.Snapshot; sn != nil && slices.Contains(sn.Roles, n.Spec.Role) && !role.Signer {
		cfg.Snapshot = sn
	}
	if b := n.Spec.Bootstrap; b != nil {
		if b.From != "" {
			cfg.Bootstrap, cfg.BootstrapAuth = fmt.Sprintf("http://%s.%s.svc:%d/snapshot", b.From, n.Namespace, supervisor.Port), true
		} else {
			cfg.Bootstrap, cfg.BootstrapSHA256 = b.URL, b.SHA256
		}
	}
	if err := r.applyAuth(ctx, n); err != nil {
		return fmt.Errorf("auth secret: %w", err)
	}
	bz, err := json.MarshalIndent(cfg, "", " ")
	if err != nil {
		return err
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: n.Name + "-node-man", Namespace: n.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Data = map[string]string{"config.json": string(bz)}
		return controllerutil.SetControllerReference(n, cm, r.Scheme())
	}); err != nil {
		return err
	}

	labels := map[string]string{"node-man.io/node": n.Name, "node-man.io/chain": c.Name, "node-man.io/role": n.Spec.Role}
	ports := slices.Concat(c.Spec.Ports, guardPorts(c), []v1.Port{{Name: "node-man", Port: supervisor.Port}})
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: n.Name, Namespace: n.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labels
		svc.Spec.Selector = labels
		svc.Spec.PublishNotReadyAddresses = true // peers and the operator must reach a node still syncing
		svc.Spec.Ports = nil
		for _, p := range ports {
			svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{Name: p.Name, Port: p.Port, TargetPort: intstr.FromInt32(p.Port)})
		}
		return controllerutil.SetControllerReference(n, svc, r.Scheme())
	}); err != nil {
		return err
	}

	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: n.Name, Namespace: n.Namespace}}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, sts, func() error {
		pods := int32(1) // never more: two copies of a validator double-sign
		if _, stop := n.Annotations[AnnStop]; stop {
			pods = 0
		}
		sts.Labels = labels
		sts.Spec.Replicas = &pods
		sts.Spec.ServiceName = n.Name
		sts.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
		if sts.CreationTimestamp.IsZero() { // immutable once made
			size, err := resource.ParseQuantity(firstOf(n.Spec.Storage, role.Storage, c.Spec.Storage, "10Gi"))
			if err != nil {
				return fmt.Errorf("storage: %w", err)
			}
			sts.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{
				ObjectMeta: metav1.ObjectMeta{Name: "data"},
				Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}}},
			}}
		}
		// OnDelete: Kubernetes never restarts the pod for a new template; the operator does, one
		// node of the chain at a time (rollout), so a node-man release or a settings change does not
		// stop every validator at once
		sts.Spec.UpdateStrategy = appsv1.StatefulSetUpdateStrategy{Type: appsv1.OnDeleteStatefulSetStrategyType}
		img, _ := target(c, n)
		sts.Spec.Template = r.pod(n, c, labels, ports, img, helperImage(sts, img, r.Image))
		return controllerutil.SetControllerReference(n, sts, r.Scheme())
	})
	if err != nil {
		return err
	}
	return r.applyPolicy(ctx, n, c, labels)
}

func (r *Reconciler) pod(n *v1.Node, c *v1.Chain, labels map[string]string, ports []v1.Port, img, helper string) corev1.PodTemplateSpec {
	grace := int64(60)
	vols := []corev1.Volume{
		{Name: "bin", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		{Name: "cfg", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: n.Name + "-node-man"}}}},
		{Name: "auth", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: authSecret(n)}}},
	}
	mounts := []corev1.VolumeMount{
		{Name: "data", MountPath: home(c)},
		{Name: "bin", MountPath: "/node-man/bin"},
		{Name: "cfg", MountPath: "/node-man/cfg"},
		{Name: "auth", MountPath: "/node-man/auth", ReadOnly: true},
	}
	if n.Spec.Keys != "" {
		vols = append(vols, corev1.Volume{Name: "keys", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: n.Spec.Keys}}})
		mounts = append(mounts, corev1.VolumeMount{Name: "keys", MountPath: "/node-man/keys", ReadOnly: true})
	}
	if g := c.Spec.Genesis; g != nil && g.ConfigMap != "" {
		vols = append(vols, corev1.Volume{Name: "genesis", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: g.ConfigMap}}}})
		mounts = append(mounts, corev1.VolumeMount{Name: "genesis", MountPath: "/node-man/genesis", ReadOnly: true})
	}
	var cports []corev1.ContainerPort
	for _, p := range ports {
		cp := corev1.ContainerPort{Name: p.Name, ContainerPort: p.Port}
		if slices.Contains(n.Spec.Public, p.Name) {
			cp.HostPort = p.Port
		}
		cports = append(cports, cp)
	}
	main := corev1.Container{
		Name: "node", Image: img,
		Command: []string{"/node-man/bin/node-man", "supervise"},
		Ports:   cports, VolumeMounts: mounts, Resources: c.Spec.Resources,
	}
	if rd := c.Spec.Readiness; rd != nil { // no liveness probe: restarts are the supervisor's job
		main.ReadinessProbe = &corev1.Probe{InitialDelaySeconds: 15, PeriodSeconds: 10,
			ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: rd.Path, Port: intstr.FromInt32(rd.Port)}}}
	}
	spec := corev1.PodSpec{
		TerminationGracePeriodSeconds: &grace,
		SecurityContext:               &corev1.PodSecurityContext{FSGroup: c.Spec.FSGroup},
		InitContainers: []corev1.Container{{Name: "node-man", Image: helper,
			Args: []string{"install", "/out/node-man"}, VolumeMounts: []corev1.VolumeMount{{Name: "bin", MountPath: "/out"}}}},
		Containers: []corev1.Container{main},
		Volumes:    vols,
	}
	if n.Spec.Host != "" {
		spec.NodeSelector = map[string]string{"kubernetes.io/hostname": n.Spec.Host}
	}
	if c.Spec.Roles[n.Spec.Role].Signer { // a busy server evicts other pods before a validator
		spec.PriorityClassName = ValidatorPriority
	}
	return corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: spec}
}

// ValidatorPriority: the PriorityClass (deploy/operator.yaml) of validator pods.
const ValidatorPriority = "node-man-validator"

// peers rebuilds the chain's peer list (ConfigMap <chain>-peers) from its nodes' identities.
func (r *Reconciler) peers(ctx context.Context, c *v1.Chain, nodes []v1.Node) (string, error) {
	if c.Spec.Peers == nil {
		return "", nil
	}
	t, err := template.New("").Option("missingkey=error").Parse(c.Spec.Peers.Format)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, n := range nodes {
		if n.Spec.Chain != c.Name || n.Status.Fields["id"] == "" {
			continue
		}
		// .IP: the node's Service IP. Unlike its name it needs no cluster DNS, so peers still
		// reconnect while the control plane (and CoreDNS with it) is down.
		ip := n.Name
		var svc corev1.Service
		if r.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: n.Name}, &svc) == nil && svc.Spec.ClusterIP != "" && svc.Spec.ClusterIP != "None" {
			ip = svc.Spec.ClusterIP
		}
		var b strings.Builder
		if err := t.Execute(&b, map[string]any{"Name": n.Name, "Host": n.Name, "IP": ip, "Fields": n.Status.Fields}); err != nil {
			return "", err
		}
		lines = append(lines, n.Name+"\t"+b.String())
	}
	sort.Strings(lines)
	list := strings.Join(lines, "\n")
	// for people (dashboard); nodes get the list over HTTP, a mounted ConfigMap updates too slowly
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: c.Name + "-peers", Namespace: c.Namespace}}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Data = map[string]string{"peers": list}
		return controllerutil.SetControllerReference(c, cm, r.Scheme())
	})
	return list, err
}

// observe reads the supervisor, carries out hold/release/restart, runs the probes and sets the status.
func (r *Reconciler) observe(ctx context.Context, n *v1.Node, c *v1.Chain, peers string) {
	lg := log.FromContext(ctx)
	var st supervisor.State
	skew, err := r.state(n, &st)
	if err != nil {
		n.Status.Phase = "Pending"
		return
	}
	post := func(path string) { r.post(ctx, n, path, "") }
	if c.Spec.Peers != nil {
		r.post(ctx, n, "/peers", peers)
	}
	switch {
	case n.Spec.Hold && st.Held == "":
		post("/hold?reason=" + maintenance)
		st.Held, st.Running = maintenance, false
	case !n.Spec.Hold && st.Held == maintenance:
		post("/release")
		st.Held = ""
	}
	for _, a := range []string{AnnRelease, AnnRestart} {
		if _, ok := n.Annotations[a]; !ok {
			continue
		}
		if a == AnnRelease {
			post("/release")
			st.Held = ""
		} else {
			post("/restart")
		}
		patch := client.MergeFrom(n.DeepCopy())
		delete(n.Annotations, a)
		if err := r.Patch(ctx, n, patch); err != nil {
			lg.Error(err, "removing annotation", "annotation", a)
		}
	}
	n.Status.Held, n.Status.Restarts, n.Status.LastExit = st.Held, st.Restarts, st.LastExit
	fields := map[string]string{"diskUsedPercent": fmt.Sprint(st.DiskUsedPercent)}
	if st.DataBytes > 0 {
		fields["dataBytes"] = fmt.Sprint(st.DataBytes)
	}
	if st.Time != 0 {
		fields["clockSkewMs"] = fmt.Sprint(skew)
	}
	if st.Identity != "" {
		fields["id"] = st.Identity
	}
	ok := st.Running
	if st.Running {
		host := fmt.Sprintf("%s.%s.svc", n.Name, n.Namespace)
		for _, p := range c.Spec.Probes {
			if len(p.Roles) > 0 && !slices.Contains(p.Roles, n.Spec.Role) {
				continue
			}
			if err := r.probe(p, host, fields); err != nil {
				ok = ok && p.Optional
				lg.V(1).Info("probe", "node", n.Name, "error", err.Error())
			}
		}
	} else if old := n.Status.Fields; old != nil { // keep what the node said last
		for k, v := range old {
			if _, set := fields[k]; !set {
				fields[k] = v
			}
		}
	}
	n.Status.Fields = fields
	switch {
	case st.Held != "":
		n.Status.Phase = "Held"
	case !st.Running:
		n.Status.Phase = "Down"
	case ok:
		n.Status.Phase = "Running"
	default:
		n.Status.Phase = "Starting"
	}
}

func (r *Reconciler) probe(p v1.Probe, host string, fields map[string]string) error {
	t, err := template.New("").Option("missingkey=error").Parse(p.URL)
	if err != nil {
		return err
	}
	var url strings.Builder
	if err := t.Execute(&url, map[string]any{"Host": host, "Fields": fields}); err != nil {
		return err
	}
	var doc any
	if err := r.getJSON(url.String(), &doc); err != nil {
		return err
	}
	for name, path := range p.Fields {
		if v, ok := lookup(doc, path); ok {
			fields[name] = v
		}
	}
	return nil
}

func (r *Reconciler) getJSON(url string, out any) error {
	resp, err := r.HTTP.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	d := json.NewDecoder(resp.Body)
	d.UseNumber()
	return d.Decode(out)
}

// lookup follows a dot path (map keys, array indexes) and formats the value found.
func lookup(doc any, path string) (string, bool) {
	for _, k := range strings.Split(path, ".") {
		switch v := doc.(type) {
		case map[string]any:
			doc = v[k]
		case []any:
			var i int
			if _, err := fmt.Sscan(k, &i); err != nil || i < 0 || i >= len(v) {
				return "", false
			}
			doc = v[i]
		default:
			return "", false
		}
	}
	switch v := doc.(type) {
	case nil:
		return "", false
	case string:
		return v, true
	case map[string]any, []any:
		bz, _ := json.Marshal(v)
		return string(bz), true
	default:
		return fmt.Sprint(v), true
	}
}

func supervisorURL(n *v1.Node) string {
	return fmt.Sprintf("http://%s.%s.svc:%d", n.Name, n.Namespace, supervisor.Port)
}

// post sends one request to the node's supervisor; failures are logged (the next poll retries).
func (r *Reconciler) post(ctx context.Context, n *v1.Node, path, body string) {
	resp, err := r.supervisorDo(n, http.MethodPost, path, body)
	if err == nil && resp.StatusCode/100 != 2 {
		err = fmt.Errorf("%s", resp.Status)
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "supervisor", "node", n.Name, "path", path)
		return
	}
	resp.Body.Close()
}

// state reads the supervisor's state, and how far its clock is from ours (ms; 0 if it does not say).
func (r *Reconciler) state(n *v1.Node, st *supervisor.State) (int64, error) {
	t0 := time.Now()
	resp, err := r.supervisorDo(n, http.MethodGet, "/state", "")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("state: %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(st); err != nil || st.Time == 0 {
		return 0, err
	}
	mid := t0.Add(time.Since(t0) / 2) // its clock was read about halfway through the request
	return st.Time - mid.UnixMilli(), nil
}

func stringsReader(s string) *strings.Reader { return strings.NewReader(s) }

// helperImage: the node-man image whose supervisor a node's pod runs. A node-man update alone does
// not restart nodes: a running StatefulSet keeps its supervisor until the chain's own image changes
// (an upgrade restarts the pod anyway); new StatefulSets take node-man's. So a supervisor must stay
// compatible with the next operators (its API: /state, /hold, /release, /peers, /restart, /snapshot).
func helperImage(sts *appsv1.StatefulSet, chainImage, own string) string {
	if sts.CreationTimestamp.IsZero() {
		return own
	}
	var helper, running string
	for _, ct := range sts.Spec.Template.Spec.InitContainers {
		if ct.Name == "node-man" {
			helper = ct.Image
		}
	}
	for _, ct := range sts.Spec.Template.Spec.Containers {
		if ct.Name == "node" {
			running = ct.Image
		}
	}
	if helper == "" || running != chainImage {
		return own
	}
	return helper
}
