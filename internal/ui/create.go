package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

type extraNode struct{ Role, Host string }

// createNetwork: a namespace, the genesis and the genesis validators' homes (a Job: the chain
// kind's generator, then `node-man load-network` puts them into Secrets in the namespace), the
// Chain, and the nodes: one validator per host given, plus the extra nodes. Streams progress.
func (s *Server) createNetwork(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name, Kind, Profile, ChainID, Admin string
		Validators                          []string // a host per genesis validator
		Extra                               []extraNode
		Force                               bool // validators on few servers on a testnet/mainnet too (one server down can stop the chain)
	}
	if !readJSON(w, r, &in) {
		return
	}
	if errs := validation.IsDNS1123Label(in.Name); len(errs) > 0 {
		bad(w, "name: "+strings.Join(errs, ", "))
		return
	}
	k, err := loadKind(in.Kind)
	if err != nil {
		bad(w, err.Error())
		return
	}
	p, ok := k.Net.Profiles[in.Profile]
	if !ok || k.Net.Generator.Image == "" {
		bad(w, "unknown profile "+in.Profile)
		return
	}
	if in.ChainID == "" {
		in.ChainID = p.ChainID
	}
	if !regexp.MustCompile(`^[a-z]+_[0-9]+-[0-9]+$`).MatchString(in.ChainID) {
		bad(w, "chain ID like nira_9988992-1")
		return
	}
	if in.Admin != "" && !regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`).MatchString(in.Admin) {
		bad(w, "admin: an 0x address")
		return
	}
	if len(in.Validators) == 0 {
		bad(w, "at least one genesis validator")
		return
	}
	if why := spread(in.Validators); why != "" && !testProfile(in.Profile) && !in.Force {
		bad(w, why)
		return
	}
	for _, h := range append(append([]string{}, in.Validators...), hostsOf(in.Extra)...) {
		if err := s.c.Get(r.Context(), client.ObjectKey{Name: h}, &corev1.Node{}); err != nil {
			bad(w, "no server "+h)
			return
		}
	}
	if err := s.c.Get(r.Context(), client.ObjectKey{Name: in.Name}, &corev1.Namespace{}); err == nil {
		bad(w, "a namespace "+in.Name+" exists")
		return
	}
	out := newStream(w)
	if why := spread(in.Validators); why != "" {
		out.say("warning: %s", why)
	}
	out.end(s.create(r.Context(), out, k, in.Name, in.Profile, p.Profile, in.ChainID, in.Admin, p.Vars, in.Validators, in.Extra, in.Force))
}

func hostsOf(e []extraNode) (h []string) {
	for _, x := range e {
		h = append(h, x.Host)
	}
	return h
}

func (s *Server) create(ctx context.Context, out *stream, k *kind, ns, profile, genProfile, chainID, admin string,
	vars map[string]string, validators []string, extra []extraNode, force bool) error {
	out.say("namespace %s", ns)
	labels := map[string]string{"node-man.io/network": profile}
	if force {
		labels[spreadLabel] = "any"
	}
	if err := s.c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: labels}}); err != nil {
		return err
	}
	// the generator
	g := k.Net.Generator
	data := map[string]any{"Validators": len(validators), "Profile": genProfile, "ChainID": chainID}
	var args []string
	for _, a := range g.Args {
		t, err := template.New("").Parse(a)
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := t.Execute(&b, data); err != nil {
			return err
		}
		args = append(args, b.String())
	}
	if admin != "" {
		args = append(args, g.Admin, admin)
	}
	genesisCM := "genesis"
	if k.Chain.Spec.Genesis != nil && k.Chain.Spec.Genesis.ConfigMap != "" {
		genesisCM = k.Chain.Spec.Genesis.ConfigMap
	}
	out.say("generating the genesis and %d validator keys (%s)", len(validators), g.Image)
	genOut, err := s.generate(ctx, out, ns, g.Image, args, []string{"load-network", "--dir", g.Out, "--genesis", g.Genesis,
		"--configmap", genesisCM, "--keep", strings.Join(g.Keep, ",")})
	if err != nil {
		s.c.Delete(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}) // nothing in it yet: free the name
		out.say("namespace %s removed", ns)
		return err
	}
	out.say("keys stored: Secrets val0-keys .. val%d-keys, network-keys (admin and operator keys)", len(validators)-1)
	// the admin wallet: given, or the generator's new one (its address in the generator's output)
	ann := map[string]string{kindAnnotation: k.Name}
	if admin == "" {
		if m := adminRe.FindStringSubmatch(genOut); m != nil {
			admin = m[1]
			out.say("admin wallet %s: new, kept in Secret network-keys (Chain tab: Export, Download admin wallet)", admin)
		}
	} else {
		out.say("admin wallet %s: yours", admin)
	}
	if admin != "" {
		ann[adminAnnot] = admin
	}
	// the Chain
	c := k.Chain.DeepCopy()
	c.ObjectMeta = metav1.ObjectMeta{Name: ns, Namespace: ns, Annotations: ann}
	if c.Spec.Vars == nil {
		c.Spec.Vars = map[string]string{}
	}
	c.Spec.Vars["chainId"] = chainID
	for key, v := range vars {
		c.Spec.Vars[key] = v
	}
	out.say("chain %s (%s)", chainID, c.Spec.Image)
	if err := s.c.Create(ctx, c); err != nil {
		return err
	}
	signer := ""
	for r, role := range c.Spec.Roles {
		if role.Signer {
			signer = r
		}
	}
	for i, h := range validators {
		n := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("val%d", i), Namespace: ns},
			Spec: v1.NodeSpec{Chain: ns, Role: signer, Host: h, Keys: fmt.Sprintf("val%d-keys", i)}}
		out.say("node %s (%s) on %s", n.Name, signer, h)
		if err := s.c.Create(ctx, n); err != nil {
			return err
		}
	}
	count := map[string]int{}
	for _, e := range extra {
		n := &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s%d", e.Role, count[e.Role]), Namespace: ns},
			Spec: v1.NodeSpec{Chain: ns, Role: e.Role, Host: e.Host}}
		count[e.Role]++
		out.say("node %s (%s) on %s", n.Name, e.Role, e.Host)
		if err := s.c.Create(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

// generate runs the generator Job in the namespace: the generator writes /out (an emptyDir), then
// node-man loads it into Secrets and a ConfigMap with a service account that may do only that.
// The Job and its account are removed after.
func (s *Server) generate(ctx context.Context, out *stream, ns, image string, args, load []string) (string, error) {
	name := "network-generator"
	meta := metav1.ObjectMeta{Name: name, Namespace: ns}
	objs := []client.Object{
		&corev1.ServiceAccount{ObjectMeta: meta},
		&rbacv1.Role{ObjectMeta: meta, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""},
			Resources: []string{"secrets", "configmaps"}, Verbs: []string{"create"}}}},
		&rbacv1.RoleBinding{ObjectMeta: meta, RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: name},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: ns}}},
	}
	zero := int32(0)
	root := int64(0)
	vol := []corev1.VolumeMount{{Name: "out", MountPath: "/out"}}
	job := &batchv1.Job{ObjectMeta: meta, Spec: batchv1.JobSpec{BackoffLimit: &zero, Template: corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{ServiceAccountName: name, RestartPolicy: corev1.RestartPolicyNever,
			Volumes:        []corev1.Volume{{Name: "out", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}}}},
			InitContainers: []corev1.Container{{Name: "generate", Image: image, Args: args, VolumeMounts: vol}},
			Containers: []corev1.Container{{Name: "load", Image: s.image, Args: load, VolumeMounts: vol,
				SecurityContext: &corev1.SecurityContext{RunAsUser: &root}}}}}}} // root: reads the generator's 0600 key files
	objs = append(objs, job)
	defer func() {
		bg := client.PropagationPolicy(metav1.DeletePropagationBackground)
		for _, o := range objs {
			s.c.Delete(context.Background(), o, bg)
		}
	}()
	for _, o := range objs {
		if err := s.c.Create(ctx, o); err != nil {
			return "", err
		}
	}
	last := ""
	for range 120 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
		}
		if err := s.c.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
			return "", err
		}
		if job.Status.Succeeded > 0 {
			return s.genLog(ctx, ns), nil
		}
		if job.Status.Failed > 0 {
			return "", fmt.Errorf("the generator failed: %s", s.jobLog(ctx, ns))
		}
		if st, bad := s.jobState(ctx, ns); st != last {
			if bad {
				return "", fmt.Errorf("the generator cannot start: %s", st)
			}
			out.say("  %s", st)
			last = st
		}
	}
	return "", fmt.Errorf("the generator took longer than 10 minutes")
}

// jobState: what the generator pod is doing; bad when it cannot start (image or config error).
func (s *Server) jobState(ctx context.Context, ns string) (string, bool) {
	var pods corev1.PodList
	s.c.List(ctx, &pods, client.InNamespace(ns), client.MatchingLabels{"job-name": "network-generator"})
	for _, p := range pods.Items {
		for _, st := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
			if w := st.State.Waiting; w != nil && w.Reason != "PodInitializing" {
				switch w.Reason {
				case "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "CreateContainerConfigError":
					return fmt.Sprintf("%s on %s: %s %s", st.Name, p.Spec.NodeName, w.Reason, w.Message), true
				}
				return fmt.Sprintf("%s on %s: %s", st.Name, p.Spec.NodeName, w.Reason), false
			}
			if st.State.Running != nil {
				return fmt.Sprintf("%s running on %s", st.Name, p.Spec.NodeName), false
			}
		}
		return string(p.Status.Phase), false
	}
	return "", false
}

const (
	adminAnnot = "node-man.io/admin" // the admin wallet's address
)

// adminRe: the admin address in the generator's output (its JSON summary: "admin": "0x...").
var adminRe = regexp.MustCompile(`"admin":\s*"(0x[0-9a-fA-F]{40})"`)

// genLog: the generator's output after it succeeded (addresses only, never keys).
func (s *Server) genLog(ctx context.Context, ns string) string {
	var pods corev1.PodList
	s.c.List(ctx, &pods, client.InNamespace(ns), client.MatchingLabels{"job-name": "network-generator"})
	for _, p := range pods.Items {
		b, _ := s.cs.CoreV1().Pods(ns).GetLogs(p.Name, &corev1.PodLogOptions{Container: "generate"}).DoRaw(ctx)
		return string(b)
	}
	return ""
}

// jobLog: the end of the failed container's output (it holds no keys: the generator prints
// addresses only, the loader names).
func (s *Server) jobLog(ctx context.Context, ns string) string {
	var pods corev1.PodList
	s.c.List(ctx, &pods, client.InNamespace(ns), client.MatchingLabels{"job-name": "network-generator"})
	for _, p := range pods.Items {
		for _, st := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
			if t := st.State.Terminated; t != nil && t.ExitCode != 0 {
				tail := int64(15)
				b, _ := s.cs.CoreV1().Pods(ns).GetLogs(p.Name, &corev1.PodLogOptions{Container: st.Name, TailLines: &tail}).DoRaw(ctx)
				return st.Name + ": " + string(b)
			}
		}
	}
	return "no log"
}

// LoadNetwork (node-man load-network, in the generator Job): each <dir>/node<i> home's config and
// data into Secret val<i>-keys (home.tgz), the genesis into a ConfigMap, the --keep files into
// Secret network-keys. Never replaces anything.
func LoadNetwork(ctx context.Context, argv []string) error {
	f := flag.NewFlagSet("load-network", flag.ContinueOnError)
	dir, genesis, cm, keep := f.String("dir", "/out", ""), f.String("genesis", "", ""), f.String("configmap", "genesis", ""), f.String("keep", "", "")
	if err := f.Parse(argv); err != nil {
		return err
	}
	b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace")
	if err != nil {
		return err
	}
	ns := string(b)
	scheme := runtime.NewScheme()
	clientgoscheme.AddToScheme(scheme)
	c, err := client.New(ctrl.GetConfigOrDie(), client.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	for i := 0; ; i++ {
		home := filepath.Join(*dir, fmt.Sprintf("node%d", i))
		if _, err := os.Stat(home); err != nil {
			break
		}
		tgz, err := tarHome(home, "config", "data")
		if err != nil {
			return err
		}
		if err := c.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("val%d-keys", i), Namespace: ns},
			Data: map[string][]byte{"home.tgz": tgz}}); err != nil {
			return err
		}
		fmt.Printf("val%d-keys\n", i)
	}
	g, err := os.ReadFile(filepath.Join(*dir, *genesis))
	if err != nil {
		return err
	}
	if err := c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: *cm, Namespace: ns},
		BinaryData: map[string][]byte{"genesis.json": g}}); err != nil {
		return err
	}
	kept := map[string][]byte{}
	for _, pat := range strings.Split(*keep, ",") {
		files, _ := filepath.Glob(filepath.Join(*dir, pat))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(*dir, f)
			kept[strings.NewReplacer("/", ".", "node", "val").Replace(rel)] = b // node0/operator.key: val0.operator.key
		}
	}
	err = c.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "network-keys", Namespace: ns}, Data: kept})
	if apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("network-keys exists")
	}
	return err
}

func tarHome(home string, dirs ...string) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, d := range dirs {
		err := filepath.WalkDir(filepath.Join(home, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			h, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(home, p)
			h.Name = filepath.ToSlash(rel)
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			if e.Type().IsRegular() {
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				_, err = tw.Write(b)
				return err
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// spread: why this validator placement is unsafe, "" if fine. Genesis validators have equal power;
// a server holding a third or more of them stops the chain when it goes down. So: at least 4
// servers, at most a third of the validators (rounded down) on each.
func spread(hosts []string) string {
	count := map[string]int{}
	for _, h := range hosts {
		count[h]++
	}
	for _, h := range slices.Sorted(maps.Keys(count)) {
		if count[h]*3 >= len(hosts) {
			return fmt.Sprintf("%s would hold %d of %d validators: if it goes down, the chain stops. Use at least 4 servers, with at most a third of the validators on each", h, count[h], len(hosts))
		}
	}
	return ""
}

// testProfile: networks where an unsafe validator spread is only a warning.
func testProfile(p string) bool { return p == "devnet" }

// adminKey: the network's admin key when node-man made and keeps it (Secret network-keys; none when
// the network was given an admin address), hex.
func (s *Server) adminKey(ctx context.Context, ns string) string {
	var sec corev1.Secret
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "network-keys"}, &sec) != nil {
		return ""
	}
	return strings.TrimSpace(string(sec.Data["admin.key"]))
}

// spreadLabel on a network's namespace: "any" when its validators may share servers (made so on
// purpose: Force), like a devnet's.
const spreadLabel = "node-man.io/spread"

// spreadFree: the network's validators may sit on few servers (a devnet, or one made with Force).
func (s *Server) spreadFree(ctx context.Context, ns string) bool {
	var o corev1.Namespace
	s.c.Get(ctx, client.ObjectKey{Name: ns}, &o)
	return testProfile(o.Labels["node-man.io/network"]) || o.Labels[spreadLabel] == "any"
}
