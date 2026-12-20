package ui

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
	"github.com/nnlgsakib/node-man/internal/operator"
	"github.com/nnlgsakib/node-man/internal/transfer"
)

// A node moves to another running server with everything it has: data, keys, signing state. Two
// pods copy its volume while it runs (internal/transfer); then it stops, what changed since is
// copied, and it starts on the new server. Two copies of a validator can never run: its pod must
// be gone before the last copy, and its volume claim is switched before a pod is made again. The
// old volume goes only once the node runs on the new server.
//
// The state is in the Node's annotation and every step can run again, so a restart of the
// dashboard (or of a server) only pauses it.
const transferAnnot = "node-man.io/transfer"

// Phases, in order. Until swap the old volume is the node's and a transfer can be cancelled.
const (
	phaseCopy  = "copy"  // the node runs, its volume is copied
	phaseFinal = "final" // no pod: the last changes are copied and checked
	phaseSwap  = "swap"  // the node's volume claim gets the new volume
	phaseStart = "start" // on the new server; the old volume is kept until it runs
)

type transferRec struct {
	To    string `json:"to"`
	From  string `json:"from"`
	Phase string `json:"phase"`
	Error string `json:"error,omitempty"` // what it waits for or why a step fails (tried again)
	Held  string `json:"held,omitempty"`  // how the node was held before, if it was
	OldPV string `json:"oldPV,omitempty"`
	NewPV string `json:"newPV,omitempty"`
	// The volumes' own reclaim policy.
	Reclaim corev1.PersistentVolumeReclaimPolicy `json:"reclaim,omitempty"`
	Stopped *time.Time                           `json:"stopped,omitempty"`
	Back    *time.Time                           `json:"back,omitempty"`
}

func transferOf(n *v1.Node) *transferRec {
	var rec transferRec
	if json.Unmarshal([]byte(n.Annotations[transferAnnot]), &rec) != nil {
		return nil
	}
	return &rec
}

func setTransfer(n *v1.Node, rec *transferRec) {
	if rec == nil {
		delete(n.Annotations, transferAnnot)
		return
	}
	if n.Annotations == nil {
		n.Annotations = map[string]string{}
	}
	b, _ := json.Marshal(rec)
	n.Annotations[transferAnnot] = string(b)
}

// transferBusy: why the node cannot be changed now, "" if it can.
func transferBusy(n *v1.Node) string {
	if rec := transferOf(n); rec != nil && rec.Phase != phaseStart {
		return fmt.Sprintf("%s is being moved to %s: wait for it, or stop the move first", n.Name, rec.To)
	}
	return ""
}

func dataClaim(node string) string    { return "data-" + node + "-0" }
func transferName(node string) string { return node + "-transfer" } // claim, Secret and the sending pod
func pullName(node, ph string) string { return node + "-transfer-" + ph }

// startTransfer: checks, then the annotation; transferLoop does the rest.
func (s *Server) startTransfer(w http.ResponseWriter, r *http.Request) {
	var in struct{ Host string }
	if !readJSON(w, r, &in) {
		return
	}
	ctx, ns, name := r.Context(), r.PathValue("ns"), r.PathValue("name")
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	var n v1.Node
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &n); err != nil {
		reply(w, nil, err)
		return
	}
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	var host corev1.Node
	if err := s.c.Get(ctx, client.ObjectKey{Name: in.Host}, &host); err != nil {
		bad(w, "no server "+in.Host)
		return
	}
	var all v1.NodeList
	if err := s.c.List(ctx, &all); err != nil {
		reply(w, nil, err)
		return
	}
	switch {
	case transferOf(&n) != nil:
		bad(w, name+" is being moved already")
		return
	case in.Host == n.Spec.Host:
		bad(w, name+" is on "+in.Host)
		return
	case s.serverDown(ctx, n.Spec.Host):
		bad(w, n.Spec.Host+" is down, its data cannot be read: use Move off the dead server")
		return
	case !serverReady(&host) || host.Spec.Unschedulable:
		bad(w, in.Host+" is down or takes no new nodes")
		return
	}
	if why := s.signerSpread(ctx, c, &n, in.Host, all.Items); why != "" {
		bad(w, why)
		return
	}
	for _, x := range all.Items { // ports opened on the server's own IP: one node each
		for _, p := range n.Spec.Public {
			if x.Spec.Host == in.Host && slices.Contains(x.Spec.Public, p) {
				bad(w, fmt.Sprintf("%s already opens its port %s on %s", x.Namespace+"/"+x.Name, p, in.Host))
				return
			}
		}
	}
	if why := s.room(&n, in.Host); why != "" {
		bad(w, why)
		return
	}
	setTransfer(&n, &transferRec{To: in.Host, From: n.Spec.Host, Phase: phaseCopy, Held: n.Status.Held})
	log.Printf("%s/%s: transfer from %s to %s asked by %s", ns, name, n.Spec.Host, in.Host, clientIP(r))
	reply(w, "ok", s.c.Update(ctx, &n))
}

func serverReady(n *corev1.Node) bool {
	return slices.ContainsFunc(n.Status.Conditions, func(c corev1.NodeCondition) bool {
		return c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
	})
}

// signerSpread: why a validator may not go to host ("" if it may).
func (s *Server) signerSpread(ctx context.Context, c *v1.Chain, n *v1.Node, host string, nodes []v1.Node) string {
	if !c.Spec.Roles[n.Spec.Role].Signer || s.spreadFree(ctx, n.Namespace) {
		return ""
	}
	hosts := []string{host}
	for _, x := range nodes {
		if x.Namespace == n.Namespace && x.Name != n.Name && c.Spec.Roles[x.Spec.Role].Signer {
			hosts = append(hosts, x.Spec.Host)
		}
	}
	return spread(hosts)
}

// room: the node's data and a tenth more must fit on the new server (as far as both are measured).
func (s *Server) room(n *v1.Node, host string) string {
	s.res.mu.Lock()
	u := s.res.now[host]
	s.res.mu.Unlock()
	data, _ := strconv.ParseFloat(n.Status.Fields["dataBytes"], 64)
	if free := u.DiskCap - u.Disk; u.Reporting && u.DiskCap > 0 && data*1.1 > free {
		return fmt.Sprintf("not enough room: %s holds %.1f GB, %s has %.1f GB free", n.Name, data/1e9, host, free/1e9)
	}
	return ""
}

// rehost: the node's server, and with it the public address it was told (bootstrap nodes).
func (s *Server) rehost(ctx context.Context, c *v1.Chain, n *v1.Node, host string) error {
	k, err := loadKind(kindOf(c))
	if err != nil {
		return err
	}
	pp := k.Net.PublicP2P
	if n.Annotations[relayAnnot] == "" && slices.Contains(n.Spec.Public, pp.Port) {
		port := portOf(c, pp.Port)
		from, to := s.serverIP(ctx, n.Spec.Host), s.serverIP(ctx, host)
		if to == "" {
			return fmt.Errorf("no address for %s", host)
		}
		for _, a := range pp.Args {
			old, err := render(a, map[string]any{"IP": from, "Port": port})
			if err != nil {
				return err
			}
			new, err := render(a, map[string]any{"IP": to, "Port": port})
			if err != nil {
				return err
			}
			for i := range n.Spec.Args {
				if n.Spec.Args[i] == old {
					n.Spec.Args[i] = new
				}
			}
		}
	}
	n.Spec.Host = host
	return nil
}

func portOf(c *v1.Chain, name string) int32 {
	for _, p := range c.Spec.Ports {
		if p.Name == name {
			return p.Port
		}
	}
	return 0
}

// cancelTransfer: the node stays where it is (it starts again if it was stopped already); the
// copy is deleted. Not once the volumes are being switched.
func (s *Server) cancelTransfer(w http.ResponseWriter, r *http.Request) {
	ctx, ns, name := r.Context(), r.PathValue("ns"), r.PathValue("name")
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	for range 5 {
		var n v1.Node
		if err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &n); err != nil {
			reply(w, nil, err)
			return
		}
		rec := transferOf(&n)
		if rec == nil {
			bad(w, name+" is not being moved")
			return
		}
		if rec.Phase != phaseCopy && rec.Phase != phaseFinal {
			bad(w, "too late to stop: "+name+" is starting on the new server. Move it back once it runs")
			return
		}
		if _, err := s.dropPods(ctx, &n); err != nil {
			reply(w, nil, err)
			return
		}
		meta := metav1.ObjectMeta{Namespace: ns, Name: transferName(name)}
		for _, o := range []client.Object{&corev1.PersistentVolumeClaim{ObjectMeta: meta}, &corev1.Secret{ObjectMeta: meta}} {
			if err := s.c.Delete(ctx, o); client.IgnoreNotFound(err) != nil {
				reply(w, nil, err)
				return
			}
		}
		setTransfer(&n, nil)
		delete(n.Annotations, operator.AnnStop)
		err := s.c.Update(ctx, &n)
		if apierrors.IsConflict(err) {
			continue
		}
		if err == nil {
			s.nodeEvent(ctx, &n, "TransferCancelled", fmt.Sprintf("stays on %s", rec.From))
		}
		reply(w, "ok", err)
		return
	}
	bad(w, "the node keeps changing: try again")
}

func (s *Server) transferLoop(ctx context.Context) {
	wait := 3 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 3 * time.Second
		var nl v1.NodeList
		if s.c.List(ctx, &nl) != nil {
			continue
		}
		for i := range nl.Items {
			if transferOf(&nl.Items[i]) != nil {
				wait = time.Second // a node may be stopped for it
				s.transferTick(ctx, client.ObjectKeyFromObject(&nl.Items[i]))
			}
		}
	}
}

// transferTick: one step for one node, then its state saved. A conflict (the node changed
// meanwhile) drops the save: the step runs again.
func (s *Server) transferTick(ctx context.Context, key client.ObjectKey) {
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var n v1.Node
	if s.c.Get(ctx, key, &n) != nil {
		return
	}
	rec := transferOf(&n)
	if rec == nil {
		return
	}
	was, phase := n.Annotations[transferAnnot], rec.Phase
	done, err := s.transferStep(ctx, &n, rec)
	rec.Error = ""
	if err != nil {
		rec.Error = err.Error()
	}
	if done {
		rec = nil
	}
	setTransfer(&n, rec)
	if n.Annotations[transferAnnot] == was {
		return
	}
	if err := s.c.Update(ctx, &n); err != nil {
		if !apierrors.IsConflict(err) {
			log.Printf("%s: transfer: %v", key, err)
		}
		return
	}
	switch {
	case done:
		log.Printf("%s: transfer done", key)
	case rec.Error != "":
		log.Printf("%s: transfer (%s): %s", key, phase, rec.Error)
	case rec.Phase != phase:
		log.Printf("%s: transfer: %s", key, rec.Phase)
	}
}

// transferStep moves the transfer on as far as it can now. It changes n and rec (saved by the
// caller); an error is shown and the step tried again.
func (s *Server) transferStep(ctx context.Context, n *v1.Node, rec *transferRec) (done bool, err error) {
	var c v1.Chain
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: n.Spec.Chain}, &c); err != nil {
		return false, err
	}
	claim := client.ObjectKey{Namespace: n.Namespace, Name: dataClaim(n.Name)}
	temp := client.ObjectKey{Namespace: n.Namespace, Name: transferName(n.Name)}
	if rec.Phase == phaseCopy || rec.Phase == phaseFinal {
		for _, name := range []string{rec.From, rec.To} {
			var h corev1.Node
			if err := s.c.Get(ctx, client.ObjectKey{Name: name}, &h); client.IgnoreNotFound(err) != nil {
				return false, err
			}
			if !serverReady(&h) {
				return false, fmt.Errorf("%s does not answer: the move goes on when it is back", name)
			}
		}
	}
	switch rec.Phase {
	case phaseCopy:
		if ok, err := s.pullPods(ctx, n, rec); !ok || err != nil {
			return false, err
		}
		var nl v1.NodeList
		if err := s.c.List(ctx, &nl, client.InNamespace(n.Namespace)); err != nil {
			return false, err
		}
		if who := stopHalts(&c, n, nl.Items); who != "" {
			return false, fmt.Errorf("waiting for %s to run: stopping %s now would halt the chain", who, n.Name)
		}
		now := time.Now().UTC()
		rec.Phase, rec.Stopped = phaseFinal, &now
		n.Annotations[operator.AnnStop] = "transfer"

	case phaseFinal:
		var sts appsv1.StatefulSet
		if err := s.c.Get(ctx, client.ObjectKeyFromObject(n), &sts); err != nil {
			return false, err
		}
		if sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 || sts.Status.ObservedGeneration < sts.Generation || sts.Status.Replicas != 0 {
			return false, nil // the operator or Kubernetes has not stopped it yet
		}
		if err := s.c.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: n.Name + "-0"}, &corev1.Pod{}); !apierrors.IsNotFound(err) {
			return false, err // still there: the node may still run
		}
		if ok, err := s.pullPods(ctx, n, rec); !ok || err != nil {
			return false, err
		}
		var from, to corev1.PersistentVolumeClaim
		var pv corev1.PersistentVolume
		if err := s.c.Get(ctx, claim, &from); err != nil {
			return false, err
		}
		if err := s.c.Get(ctx, temp, &to); err != nil {
			return false, err
		}
		if err := s.c.Get(ctx, client.ObjectKey{Name: from.Spec.VolumeName}, &pv); err != nil {
			return false, err
		}
		if to.Spec.VolumeName == "" || to.Spec.VolumeName == from.Spec.VolumeName {
			return false, fmt.Errorf("no new volume")
		}
		rec.OldPV, rec.NewPV, rec.Reclaim = from.Spec.VolumeName, to.Spec.VolumeName, pv.Spec.PersistentVolumeReclaimPolicy
		rec.Phase = phaseSwap

	case phaseSwap:
		// both volumes stay while their claims go
		for _, v := range []string{rec.OldPV, rec.NewPV} {
			if err := s.reclaim(ctx, v, corev1.PersistentVolumeReclaimRetain); err != nil {
				return false, err
			}
		}
		if left, err := s.dropPods(ctx, n); left || err != nil {
			return false, err
		}
		var cur, tmp corev1.PersistentVolumeClaim
		curErr, tmpErr := s.c.Get(ctx, claim, &cur), s.c.Get(ctx, temp, &tmp)
		if client.IgnoreNotFound(curErr) != nil || client.IgnoreNotFound(tmpErr) != nil {
			return false, fmt.Errorf("volume claims: %v %v", curErr, tmpErr)
		}
		old := curErr == nil && cur.Spec.VolumeName == rec.OldPV
		if tmpErr == nil {
			if err := s.deleteThis(ctx, &tmp); err != nil {
				return false, err
			}
		}
		if old {
			if err := s.deleteThis(ctx, &cur); err != nil {
				return false, err
			}
		}
		if old || tmpErr == nil {
			return false, nil // next time they are gone
		}
		var pv corev1.PersistentVolume
		if err := s.c.Get(ctx, client.ObjectKey{Name: rec.NewPV}, &pv); err != nil {
			return false, err
		}
		if ref := pv.Spec.ClaimRef; ref == nil || ref.Name != claim.Name || (ref.UID != "" && ref.UID != cur.UID) {
			pv.Spec.ClaimRef = &corev1.ObjectReference{Kind: "PersistentVolumeClaim", APIVersion: "v1", Namespace: claim.Namespace, Name: claim.Name}
			if err := s.c.Update(ctx, &pv); err != nil {
				return false, err
			}
		}
		if curErr != nil {
			labels := map[string]string{"node-man.io/node": n.Name, "node-man.io/chain": n.Spec.Chain, "node-man.io/role": n.Spec.Role}
			return false, s.c.Create(ctx, &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Namespace: claim.Namespace, Name: claim.Name, Labels: labels},
				Spec: corev1.PersistentVolumeClaimSpec{AccessModes: pv.Spec.AccessModes, VolumeName: pv.Name, StorageClassName: &pv.Spec.StorageClassName,
					Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: pv.Spec.Capacity[corev1.ResourceStorage]}}},
			})
		}
		if cur.Spec.VolumeName != rec.NewPV {
			return false, fmt.Errorf("volume claim %s holds %s, not the copy %s", claim.Name, cur.Spec.VolumeName, rec.NewPV)
		}
		if cur.Status.Phase != corev1.ClaimBound {
			return false, nil
		}
		if err := s.reclaim(ctx, rec.NewPV, rec.Reclaim); err != nil {
			return false, err
		}
		if err := s.rehost(ctx, &c, n, rec.To); err != nil {
			return false, err
		}
		delete(n.Annotations, operator.AnnStop)
		now := time.Now().UTC()
		rec.Phase, rec.Back = phaseStart, &now

	case phaseStart:
		st := n.Status
		if st.Phase != "Running" && (st.Phase != "Held" || st.Held == operator.Moving || (st.Held != rec.Held && !n.Spec.Hold)) {
			if rec.Back != nil && time.Since(*rec.Back) > 3*time.Minute {
				return false, fmt.Errorf("not running on %s yet (%s %s): see its logs. The old copy on %s is kept until it runs", rec.To, st.Phase, st.Held, rec.From)
			}
			return false, nil
		}
		if err := s.reclaim(ctx, rec.OldPV, rec.Reclaim); client.IgnoreNotFound(err) != nil {
			return false, err
		}
		s.c.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: n.Namespace, Name: transferName(n.Name)}})
		msg := fmt.Sprintf("moved from %s to %s", rec.From, rec.To)
		if rec.Stopped != nil {
			msg += fmt.Sprintf(", not running for about %s", time.Since(*rec.Stopped).Round(time.Second))
		}
		s.nodeEvent(ctx, n, "Transferred", msg)
		return true, nil
	default:
		return false, fmt.Errorf("unknown phase %q", rec.Phase)
	}
	return false, nil
}

// stopHalts: the validator the chain also misses when stopping n now would leave it without two
// thirds; "" when n may stop (no validator, enough others, or the chain is that small anyway).
func stopHalts(c *v1.Chain, n *v1.Node, nodes []v1.Node) string {
	if !c.Spec.Roles[n.Spec.Role].Signer || n.Status.Phase != "Running" {
		return ""
	}
	total, up, down := 0, 0, ""
	for _, x := range nodes {
		if x.Spec.Chain != c.Name || !c.Spec.Roles[x.Spec.Role].Signer {
			continue
		}
		total++
		if x.Status.Phase == "Running" {
			up++
		} else if down == "" {
			down = x.Name
		}
	}
	if up*3 > total*2 && (up-1)*3 <= total*2 {
		return down
	}
	return ""
}

// pullPods: the pods of this phase, made when missing: one serving the old volume on the old
// server, one copying into the new volume on the new one. ok once the copy of the phase is done.
func (s *Server) pullPods(ctx context.Context, n *v1.Node, rec *transferRec) (ok bool, err error) {
	name := transferName(n.Name)
	meta := func(name string) metav1.ObjectMeta {
		yes := true
		return metav1.ObjectMeta{Namespace: n.Namespace, Name: name, Labels: map[string]string{"app": "node-man-transfer", "node-man.io/transfer": n.Name},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: v1.GroupVersion.String(), Kind: "Node", Name: n.Name, UID: n.UID, BlockOwnerDeletion: &yes}}}
	}
	var pull corev1.Pod
	pullKey := client.ObjectKey{Namespace: n.Namespace, Name: pullName(n.Name, rec.Phase)}
	pullErr := s.c.Get(ctx, pullKey, &pull)
	if client.IgnoreNotFound(pullErr) != nil {
		return false, pullErr
	}
	if pullErr == nil && pull.DeletionTimestamp == nil && pull.Status.Phase == corev1.PodSucceeded {
		return true, nil
	}
	sec := &corev1.Secret{ObjectMeta: meta(name), Data: map[string][]byte{"token": []byte(rand.Text())}}
	if err := s.c.Create(ctx, sec); err != nil && !apierrors.IsAlreadyExists(err) {
		return false, err
	}
	var from, to corev1.PersistentVolumeClaim
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: dataClaim(n.Name)}, &from); err != nil {
		return false, fmt.Errorf("the node's volume: %w", err)
	}
	err = s.c.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: name}, &to)
	if apierrors.IsNotFound(err) {
		err = s.c.Create(ctx, &corev1.PersistentVolumeClaim{ObjectMeta: meta(name), Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: from.Spec.AccessModes, StorageClassName: from.Spec.StorageClassName, Resources: from.Spec.Resources}})
	} else if err == nil && to.DeletionTimestamp != nil {
		return false, nil // left by a cancelled transfer
	}
	if err != nil {
		return false, err
	}
	root, grace := int64(0), int64(5) // the copy keeps every file's owner and mode
	pod := func(name, claim string, ro bool, args ...string) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: meta(name), Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyOnFailure, TerminationGracePeriodSeconds: &grace,
			AutomountServiceAccountToken: new(bool),
			Containers: []corev1.Container{{Name: "transfer", Image: s.image, Args: args,
				SecurityContext:          &corev1.SecurityContext{RunAsUser: &root, RunAsGroup: &root},
				TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
				Env: []corev1.EnvVar{{Name: transfer.TokenEnv, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: transferName(n.Name)}, Key: "token"}}}},
				VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data", ReadOnly: ro}}}},
			Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: ro}}}},
		}}
	}
	var send corev1.Pod
	err = s.c.Get(ctx, client.ObjectKey{Namespace: n.Namespace, Name: name}, &send)
	if apierrors.IsNotFound(err) {
		p := pod(name, from.Name, true, "transfer-serve", "/data")
		p.Spec.NodeName = rec.From // not through the scheduler: the old server may take no new nodes by now
		p.Spec.Containers[0].ReadinessProbe = &corev1.Probe{PeriodSeconds: 1, ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromInt32(transfer.Port)}}}
		return false, s.c.Create(ctx, p)
	}
	if err != nil {
		return false, err
	}
	if send.DeletionTimestamp != nil {
		return false, nil
	}
	if send.Status.Phase == corev1.PodFailed || send.Status.Phase == corev1.PodSucceeded { // evicted, say
		return false, s.c.Delete(ctx, &send)
	}
	if send.Status.PodIP == "" || !podReady(&send) {
		return false, podTrouble(&send)
	}
	url := "http://" + net.JoinHostPort(send.Status.PodIP, strconv.Itoa(transfer.Port)) + "/"
	if apierrors.IsNotFound(pullErr) {
		args := []string{"transfer-pull", url, "/data"}
		if rec.Phase == phaseFinal {
			args = append(args, "final")
		}
		p := pod(pullKey.Name, name, false, args...)
		p.Spec.NodeSelector = map[string]string{"kubernetes.io/hostname": rec.To}
		return false, s.c.Create(ctx, p)
	}
	if pull.DeletionTimestamp != nil {
		return false, nil
	}
	if pull.Status.Phase == corev1.PodFailed || !slices.Contains(pull.Spec.Containers[0].Args, url) { // evicted, or the other pod was made again
		return false, s.c.Delete(ctx, &pull)
	}
	return false, podTrouble(&pull)
}

func podReady(p *corev1.Pod) bool {
	return slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

// podTrouble: why a pod does not get on: not placed, no image, or how it failed last.
func podTrouble(p *corev1.Pod) error {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && time.Since(c.LastTransitionTime.Time) > 30*time.Second {
			return fmt.Errorf("%s: %s", p.Name, c.Message)
		}
	}
	for _, c := range p.Status.ContainerStatuses {
		if t := c.LastTerminationState.Terminated; t != nil && t.ExitCode != 0 && (c.State.Running == nil || time.Since(c.State.Running.StartedAt.Time) < 10*time.Second) {
			l := strings.Split(strings.TrimSpace(t.Message), "\n")
			return fmt.Errorf("%s", strings.TrimPrefix(l[len(l)-1], "node-man: "))
		}
		if w := c.State.Waiting; w != nil && strings.Contains(w.Reason, "Image") {
			return fmt.Errorf("%s: %s", p.Name, w.Message)
		}
	}
	return nil
}

// dropPods deletes the transfer's pods; left: some are still there.
func (s *Server) dropPods(ctx context.Context, n *v1.Node) (left bool, err error) {
	zero := int64(0)
	for _, name := range []string{transferName(n.Name), pullName(n.Name, phaseCopy), pullName(n.Name, phaseFinal)} {
		err := s.c.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: n.Namespace, Name: name}}, &client.DeleteOptions{GracePeriodSeconds: &zero})
		if client.IgnoreNotFound(err) != nil {
			return true, err
		}
		left = left || err == nil
	}
	return left, nil
}

// deleteThis: exactly this claim, not another one made under its name since.
func (s *Server) deleteThis(ctx context.Context, p *corev1.PersistentVolumeClaim) error {
	if p.DeletionTimestamp != nil {
		return nil
	}
	return client.IgnoreNotFound(s.c.Delete(ctx, p, client.Preconditions{UID: &p.UID}))
}

// reclaim sets what happens to a volume without its claim.
func (s *Server) reclaim(ctx context.Context, name string, policy corev1.PersistentVolumeReclaimPolicy) error {
	var pv corev1.PersistentVolume
	if err := s.c.Get(ctx, client.ObjectKey{Name: name}, &pv); err != nil || pv.Spec.PersistentVolumeReclaimPolicy == policy {
		return err
	}
	pv.Spec.PersistentVolumeReclaimPolicy = policy
	return s.c.Update(ctx, &pv)
}

func (s *Server) nodeEvent(ctx context.Context, n *v1.Node, reason, msg string) {
	now := metav1.Now()
	s.c.Create(ctx, &corev1.Event{ObjectMeta: metav1.ObjectMeta{GenerateName: n.Name + "-", Namespace: n.Namespace},
		InvolvedObject: corev1.ObjectReference{APIVersion: v1.GroupVersion.String(), Kind: "Node", Namespace: n.Namespace, Name: n.Name, UID: n.UID},
		Type:           "Normal", Reason: reason, Message: msg, Source: corev1.EventSource{Component: "node-man-ui"},
		FirstTimestamp: now, LastTimestamp: now, Count: 1})
}

// transferInfo: the node's transfer for its page, with how far the running copy is.
func (s *Server) transferInfo(ctx context.Context, n *v1.Node) any {
	rec := transferOf(n)
	if rec == nil {
		return nil
	}
	var p transfer.Progress
	if rec.Phase == phaseCopy || rec.Phase == phaseFinal {
		tail := int64(1)
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if b, err := s.cs.CoreV1().Pods(n.Namespace).GetLogs(pullName(n.Name, rec.Phase), &corev1.PodLogOptions{TailLines: &tail}).DoRaw(ctx); err == nil {
			json.Unmarshal(b, &p)
		}
	}
	return map[string]any{"To": rec.To, "From": rec.From, "Phase": rec.Phase, "Error": rec.Error, "Stopped": rec.Stopped, "Progress": p}
}
