package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// The explorer: the chain kind's explorer.yaml, filled with these values and applied in the
// network's namespace. The values are kept on its Ingress, so an update changes only what is
// given. Its objects carry label node-man.io/app=explorer.
type explorerValues struct {
	Host, Port, RPCURL, Server, Archive, Title, Version, CertResolver string
	ChainNumber                                                       string
	Testnet, Paused                                                   bool // Paused: no part runs; data and settings stay
	Plain                                                             bool // plain HTTP (public access: test)
	Private                                                           bool // not published: no public router
	// BackendImage, FrontendImage: whole image names (another registry or tag); empty: the
	// nira-explorer images of Version. BackendEnv, FrontendEnv: environment added to or changed
	// from the template's; an empty value removes a variable. Stored in plain text (Ingress
	// annotation): no secrets.
	BackendImage, FrontendImage string
	BackendEnv, FrontendEnv     map[string]string
}

const (
	appLabel     = "node-man.io/app"
	valuesAnnot  = "node-man.io/explorer"
	explorerName = "explorer" // its Ingress
)

func (s *Server) hasExplorer(r *http.Request, ns string) bool {
	return s.c.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: explorerName}, &networkingv1.Ingress{}) == nil
}

func (s *Server) explorer(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	var ing networkingv1.Ingress
	err := s.c.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: explorerName}, &ing)
	if apierrors.IsNotFound(err) {
		reply(w, map[string]any{"deployed": false}, nil)
		return
	}
	if err != nil {
		reply(w, nil, err)
		return
	}
	var v explorerValues
	json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
	if v.Host == "" && len(ing.Spec.Rules) > 0 { // deployed without the dashboard: what it runs
		v.Host = ing.Spec.Rules[0].Host
		var d appsv1.Deployment
		if s.c.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: "explorer-backend"}, &d) == nil {
			v.Server = d.Spec.Template.Spec.NodeSelector["kubernetes.io/hostname"]
			if img := d.Spec.Template.Spec.Containers[0].Image; strings.Contains(img, ":") {
				v.Version = img[strings.LastIndex(img, ":")+1:]
			}
		}
	}
	type part struct {
		Name          string
		Ready, Wanted int32
		Image         string
		Env           []string // what it runs with: NAME=value, a Secret's shown as NAME=(secret)
	}
	var parts []part
	var ds appsv1.DeploymentList
	var ss appsv1.StatefulSetList
	s.c.List(r.Context(), &ds, client.InNamespace(ns), client.MatchingLabels{appLabel: "explorer"})
	s.c.List(r.Context(), &ss, client.InNamespace(ns), client.MatchingLabels{appLabel: "explorer"})
	for _, d := range ds.Items {
		parts = append(parts, part{d.Name, d.Status.ReadyReplicas, *d.Spec.Replicas, d.Spec.Template.Spec.Containers[0].Image, envList(d.Spec.Template.Spec.Containers[0].Env)})
	}
	for _, d := range ss.Items {
		parts = append(parts, part{d.Name, d.Status.ReadyReplicas, *d.Spec.Replicas, d.Spec.Template.Spec.Containers[0].Image, nil})
	}
	// indexing, from the backend itself
	stats := map[string]any{}
	hc := &http.Client{Timeout: 3 * time.Second}
	for _, p := range []string{"stats", "main-page/indexing-status"} {
		if v.Paused {
			break
		}
		if res, err := hc.Get(fmt.Sprintf("http://explorer-backend.%s.svc:4000/api/v2/%s", ns, p)); err == nil {
			json.NewDecoder(res.Body).Decode(&stats)
			res.Body.Close()
		}
	}
	url := appURL(v.Host, v.Port, v.Plain)
	reply(w, map[string]any{"deployed": true, "values": v, "parts": parts, "url": url, "latest": latestExplorer(), "stats": map[string]any{
		"blocks": stats["total_blocks"], "transactions": stats["total_transactions"],
		"indexedBlocks": stats["indexed_blocks_ratio"], "finished": stats["finished_indexing_blocks"]}}, nil)
}

// deployExplorer: deploy, or update with the values given (empty keeps the current one).
func (s *Server) deployExplorer(w http.ResponseWriter, r *http.Request) {
	var in explorerValues
	if !readJSON(w, r, &in) {
		return
	}
	ctx, ns := r.Context(), r.PathValue("ns")
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	k, err := loadKind(kindOf(c))
	if err != nil || k.Explorer == "" {
		bad(w, "this chain kind has no explorer")
		return
	}
	// current values, then the ones given
	var v explorerValues
	var ing networkingv1.Ingress
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: explorerName}, &ing) == nil {
		json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
	}
	var cur, given map[string]any
	b, _ := json.Marshal(v)
	json.Unmarshal(b, &cur)
	b, _ = json.Marshal(in)
	json.Unmarshal(b, &given)
	for key, x := range given {
		if x != nil && x != "" && x != false {
			cur[key] = x
		}
	}
	cur["Testnet"] = in.Testnet
	b, _ = json.Marshal(cur)
	json.Unmarshal(b, &v)
	// as given (the form sends them all): empty goes back to the default
	v.BackendImage, v.FrontendImage, v.BackendEnv, v.FrontendEnv = in.BackendImage, in.FrontendImage, in.BackendEnv, in.FrontendEnv
	for _, img := range []string{v.BackendImage, v.FrontendImage, v.Version} {
		if img != "" && !imageRe.MatchString(img) { // goes into the template's YAML
			bad(w, fmt.Sprintf("%q: not an image name or version", img))
			return
		}
	}
	// defaults from the network
	if v.Archive == "" {
		var nl v1.NodeList
		s.c.List(ctx, &nl, client.InNamespace(ns))
		for _, n := range nl.Items {
			if n.Spec.Role == "archive" {
				v.Archive = n.Name
				if v.Server == "" {
					v.Server = n.Spec.Host
				}
			}
		}
	}
	if v.Archive == "" {
		bad(w, "the explorer reads an archive node: add one (role archive) first")
		return
	}
	if v.Version == "" {
		v.Version = "0.1.3"
	}
	if v.Title == "" {
		v.Title = ns
	}
	if v.ChainNumber == "" { // nira_9988991-1: 9988991
		if m := regexp.MustCompile(`_(\d+)-`).FindStringSubmatch(c.Spec.Vars["chainId"]); m != nil {
			v.ChainNumber = m[1]
		}
	}
	if v.RPCURL == "" {
		for _, e := range c.Spec.Endpoints {
			if e.Port == "evm" {
				v.RPCURL = s.endpointURL(ctx, e)
			}
		}
	}
	if v.Host == "" || v.Server == "" {
		bad(w, "host and server are needed")
		return
	}
	e := s.edge(ctx)
	v.Plain = e.plain()
	if e.Mode != "domain" {
		v.CertResolver = ""
	}
	if e.plain() && v.Port == "" && e.Port != 0 && e.Port != 80 {
		v.Port = strconv.Itoa(e.Port)
	}
	if err := s.applyExplorer(ctx, ns, k.Explorer, v); err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, v, nil)
}

// docSep splits a multi-document YAML, with any line ending (a Windows checkout has CRLF).
var docSep = regexp.MustCompile(`(?m)^---[ \t]*\r?$`)

// pauseExplorer: {On} stops every part of the explorer, or starts them again. Its database, address and
// settings stay; an update keeps it paused.
func (s *Server) pauseExplorer(w http.ResponseWriter, r *http.Request) {
	var in struct{ On bool }
	if !readJSON(w, r, &in) {
		return
	}
	ns := r.PathValue("ns")
	var ing networkingv1.Ingress
	if err := s.c.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: explorerName}, &ing); err != nil {
		reply(w, nil, err)
		return
	}
	var v explorerValues
	json.Unmarshal([]byte(ing.Annotations[valuesAnnot]), &v)
	if v.Host == "" {
		bad(w, "this explorer was deployed without the dashboard: save its settings here once first")
		return
	}
	c, err := s.chainIn(r, ns)
	if err != nil {
		reply(w, nil, err)
		return
	}
	k, err := loadKind(kindOf(c))
	if err != nil {
		reply(w, nil, err)
		return
	}
	v.Paused = in.On
	reply(w, "ok", s.applyExplorer(r.Context(), ns, k.Explorer, v))
}

func (s *Server) applyExplorer(ctx context.Context, ns, tmpl string, v explorerValues) error {
	// its secrets, once
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "explorer", Namespace: ns}, Data: map[string][]byte{
		"db-password": []byte(randHex(24)), "secret-key-base": []byte(randHex(64))}}
	if err := s.c.Create(ctx, sec); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return s.applyApp(ctx, ns, "explorer", tmpl, v)
}

// applyApp applies a chain kind's app template (explorer, faucet) filled with v, in namespace ns.
// Its objects (and pods) carry label node-man.io/app=<app>; its Ingress keeps v, as JSON, in
// annotation node-man.io/<app>.
func (s *Server) applyApp(ctx context.Context, ns, app, tmpl string, v any) error {
	t, err := template.New(app).Parse(tmpl)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, v); err != nil {
		return err
	}
	vals, _ := json.Marshal(v)
	for _, doc := range docSep.Split(buf.String(), -1) {
		var m map[string]any
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
			return err
		}
		if m == nil {
			continue
		}
		u := &unstructured.Unstructured{Object: m}
		u.SetNamespace(ns)
		l := u.GetLabels()
		if l == nil {
			l = map[string]string{}
		}
		l[appLabel] = app
		u.SetLabels(l)
		if u.GetKind() == "Ingress" {
			a := u.GetAnnotations()
			a["node-man.io/"+app] = string(vals)
			u.SetAnnotations(a)
		}
		if eo, ok := v.(envOverrides); ok && u.GetKind() == "Deployment" {
			if err := mergeEnv(m, eo.envFor(u.GetName())); err != nil {
				return fmt.Errorf("%s: %w", u.GetName(), err)
			}
		}
		// pods carry the label too (status, restart)
		if tl, ok, _ := unstructured.NestedStringMap(m, "spec", "template", "metadata", "labels"); ok {
			tl[appLabel] = app
			unstructured.SetNestedStringMap(m, tl, "spec", "template", "metadata", "labels")
		}
		if err := s.c.Patch(ctx, u, client.Apply, client.FieldOwner("node-man-ui"), client.ForceOwnership); err != nil {
			return fmt.Errorf("%s %s: %w", u.GetKind(), u.GetName(), err)
		}
	}
	return nil
}

// restartExplorer: every part, or only ?part=explorer-backend (explorer-frontend, ...).
func (s *Server) restartExplorer(w http.ResponseWriter, r *http.Request) {
	var ds appsv1.DeploymentList
	if err := s.c.List(r.Context(), &ds, client.InNamespace(r.PathValue("ns")), client.MatchingLabels{appLabel: "explorer"}); err != nil {
		reply(w, nil, err)
		return
	}
	if part := r.URL.Query().Get("part"); part != "" {
		ds.Items = slices.DeleteFunc(ds.Items, func(d appsv1.Deployment) bool { return d.Name != part })
		if len(ds.Items) == 0 {
			bad(w, "no part "+part)
			return
		}
	}
	p := []byte(fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"node-man.io/restartedAt":%q}}}}}`, time.Now().UTC().Format(time.RFC3339)))
	for i := range ds.Items {
		if err := s.c.Patch(r.Context(), &ds.Items[i], client.RawPatch("application/merge-patch+json", p)); err != nil {
			reply(w, nil, err)
			return
		}
	}
	reply(w, "ok", nil)
}

// deleteExplorer: its workloads, services and ingress; its database volume too only with wipe=1.
func (s *Server) deleteExplorer(w http.ResponseWriter, r *http.Request) {
	ctx, ns := r.Context(), r.PathValue("ns")
	sel := []client.DeleteAllOfOption{client.InNamespace(ns), client.MatchingLabels{appLabel: "explorer"}}
	for _, o := range []client.Object{&appsv1.Deployment{}, &appsv1.StatefulSet{}, &networkingv1.Ingress{}} {
		if err := s.c.DeleteAllOf(ctx, o, sel...); err != nil {
			reply(w, nil, err)
			return
		}
	}
	var svcs corev1.ServiceList // services: no DeleteAllOf
	s.c.List(ctx, &svcs, client.InNamespace(ns), client.MatchingLabels{appLabel: "explorer"})
	for i := range svcs.Items {
		s.c.Delete(ctx, &svcs.Items[i])
	}
	if r.URL.Query().Get("wipe") == "1" {
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "data-explorer-db-0", Namespace: ns}}
		if err := s.c.Delete(ctx, pvc); err != nil && !apierrors.IsNotFound(err) {
			reply(w, nil, err)
			return
		}
	}
	reply(w, "ok", nil)
}

// envOverrides: an app's environment changes per Deployment (by name).
type envOverrides interface {
	envFor(deployment string) map[string]string
}

func (v explorerValues) envFor(d string) map[string]string {
	switch d {
	case "explorer-backend":
		return v.BackendEnv
	case "explorer-frontend":
		return v.FrontendEnv
	}
	return nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// imageRe: an image name, e.g. ghcr.io/me/blockscout:1.2 or @sha256:...; also a bare version.
var imageRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,254}$`)

// mergeEnv: env (name: value) into a Deployment's first container, replacing a variable of the
// same name in place; an empty value removes it. A name the template sets from a Secret
// (passwords) cannot be changed.
func mergeEnv(m map[string]any, env map[string]string) error {
	if len(env) == 0 {
		return nil
	}
	cs, _, _ := unstructured.NestedSlice(m, "spec", "template", "spec", "containers")
	if len(cs) == 0 {
		return nil
	}
	c := cs[0].(map[string]any)
	list, _ := c["env"].([]any)
	out := []any{}
	seen := map[string]bool{}
	for _, e := range list {
		em := e.(map[string]any)
		name, _ := em["name"].(string)
		val, set := env[name]
		if !set {
			out = append(out, e)
			continue
		}
		if _, fromSecret := em["valueFrom"]; fromSecret {
			return fmt.Errorf("%s comes from a Secret: not changed here", name)
		}
		seen[name] = true
		if val != "" {
			out = append(out, map[string]any{"name": name, "value": val})
		}
	}
	names := slices.Sorted(maps.Keys(env)) // a stable order: no restart without a change
	for _, name := range names {
		if !envName.MatchString(name) {
			return fmt.Errorf("%q: not a variable name", name)
		}
		if !seen[name] && env[name] != "" {
			out = append(out, map[string]any{"name": name, "value": env[name]})
		}
	}
	c["env"] = out
	return unstructured.SetNestedSlice(m, cs, "spec", "template", "spec", "containers")
}

// latestExplorer: the newest nira-explorer release ("0.1.3"), from GitHub, kept an hour; "" when
// unknown (offline).
func latestExplorer() string {
	latestMu.Lock()
	defer latestMu.Unlock()
	if time.Since(latestAt) < time.Hour {
		return latestTag
	}
	latestAt = time.Now()
	hc := &http.Client{Timeout: 3 * time.Second}
	res, err := hc.Get("https://api.github.com/repos/nnlgsakib/nira-explorer/releases/latest")
	if err != nil {
		return latestTag
	}
	defer res.Body.Close()
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if res.StatusCode == 200 && json.NewDecoder(res.Body).Decode(&rel) == nil {
		latestTag = strings.TrimPrefix(rel.Tag, "v")
	}
	return latestTag
}

var (
	latestMu  sync.Mutex
	latestAt  time.Time
	latestTag string
)

func envList(env []corev1.EnvVar) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		v := e.Value
		if e.ValueFrom != nil {
			v = "(secret)"
		}
		out = append(out, e.Name+"="+v)
	}
	return out
}
