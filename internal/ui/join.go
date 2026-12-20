package ui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	v1 "github.com/nnlgsakib/node-man/api/v1alpha1"
)

// A new validator joins a running chain (the kind's `join`): its node makes its keys and syncs,
// the operator wallet gets the bond, then sends the chain's register transaction. The wallet is
// the person's own (browser wallet) or a key node-man keeps (Secret <node>-operator). The setup
// lives in the Node's annotation, so it survives the browser and the dashboard.
const (
	joinAnnot  = "node-man.io/join"
	gasReserve = 500_000 // ponytail: fee reserve on top of the tx value (gas × price); estimate per tx if a chain needs more
)

type joinConf struct {
	Role   string
	After  struct{ Field, Value string } // the node is synced: its probe field has this value
	Tx     []string                      // run in the node's pod: prints JSON {to, value (wei), data}
	RPC    string                        `json:"rpc"` // port: EVM JSON-RPC
	Status string                        // probe field, present once registered
	Tool   string                        // image with cast: address of a kept key, sending with it
}

type regTx struct{ To, Value, Data string }

type joinRec struct {
	Operator string `json:"operator,omitempty"`
	Keep     bool   `json:"keep,omitempty"`    // node-man holds the operator key
	Removed  bool   `json:"removed,omitempty"` // the key left the cluster once the validator ran (to a cold wallet)
	Auto     bool   `json:"auto,omitempty"`    // node-man sends once the node is synced and funded
	Tx       *regTx `json:"tx,omitempty"`      // built once per operator
	Hash     string `json:"hash,omitempty"`
	Error    string `json:"error,omitempty"`
}

type joinCtx struct {
	n   *v1.Node
	c   *v1.Chain
	k   *kind
	j   joinConf
	rec joinRec
}

var (
	hexAddr = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	hexData = regexp.MustCompile(`^0x[0-9a-fA-F]*$`)
	hexHash = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
	decimal = regexp.MustCompile(`^[0-9]+$`)
)

func (s *Server) joinOf(ctx context.Context, ns, name string) (*joinCtx, error) {
	jc := &joinCtx{n: &v1.Node{}, c: &v1.Chain{}}
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, jc.n); err != nil {
		return nil, err
	}
	if err := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: jc.n.Spec.Chain}, jc.c); err != nil {
		return nil, err
	}
	k, err := loadKind(kindOf(jc.c))
	if err != nil {
		return nil, err
	}
	jc.k, jc.j = k, k.Net.Join
	if len(jc.j.Tx) == 0 || jc.j.Role != jc.n.Spec.Role {
		return nil, fmt.Errorf("%s nodes of this chain have no join steps", jc.n.Spec.Role)
	}
	if a := jc.n.Annotations[joinAnnot]; a != "" {
		json.Unmarshal([]byte(a), &jc.rec)
	}
	return jc, nil
}

func (s *Server) saveJoin(ctx context.Context, jc *joinCtx) error {
	b, _ := json.Marshal(jc.rec)
	p, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{joinAnnot: string(b)}}})
	return s.c.Patch(ctx, jc.n, client.RawPatch("application/merge-patch+json", p))
}

type joinOut struct {
	joinRec
	Synced         bool
	Height, Status string
	Balance, Need  string // wei
	Funded         bool
	Symbol         string
	Receipt        string // "", pending, ok, failed
	Problem        string // why the register transaction would fail now
}

func (o *joinOut) ready() bool {
	return o.Status == "" && o.Synced && o.Funded && o.Tx != nil && o.Problem == "" && o.Receipt != "pending" && o.Receipt != "ok"
}

func (s *Server) joinState(ctx context.Context, jc *joinCtx) joinOut {
	f := jc.n.Status.Fields
	p := jc.n.Status.Phase // Starting too: an existing chain's status probe fails before the node registers
	o := joinOut{joinRec: jc.rec, Synced: (p == "Running" || p == "Starting") && f[jc.j.After.Field] == jc.j.After.Value,
		Height: f["height"], Status: f[jc.j.Status], Symbol: jc.k.Net.Symbol}
	if o.Operator == "" {
		return o
	}
	if o.Tx == nil && (p == "Running" || p == "Starting") { // the pod runs: its keys are there
		if tx, err := s.buildTx(ctx, jc); err != nil {
			o.Problem = "building the register transaction: " + err.Error()
		} else {
			jc.rec.Tx, o.Tx = tx, tx
			s.saveJoin(ctx, jc)
		}
	}
	url, err := s.chainRPC(ctx, jc)
	if err != nil {
		o.Problem = err.Error()
		return o
	}
	var bal, price string
	if ethCall(ctx, url, "eth_getBalance", &bal, o.Operator, "latest") != nil || ethCall(ctx, url, "eth_gasPrice", &price) != nil {
		o.Problem = "cannot read the operator's balance"
		return o
	}
	b, gp := hexInt(bal), hexInt(price)
	o.Balance = b.String()
	if o.Tx != nil {
		need, _ := new(big.Int).SetString(o.Tx.Value, 10)
		need.Add(need, gp.Mul(gp, big.NewInt(gasReserve)))
		o.Need, o.Funded = need.String(), b.Cmp(need) >= 0
	}
	if o.Hash != "" {
		var rc *struct{ Status string }
		if err := ethCall(ctx, url, "eth_getTransactionReceipt", &rc, o.Hash); err == nil {
			switch {
			case rc == nil:
				o.Receipt = "pending"
			case rc.Status == "0x1":
				o.Receipt = "ok"
			default:
				o.Receipt = "failed"
			}
		}
	}
	if o.Status == "" && o.Funded && o.Tx != nil && o.Receipt != "pending" && o.Receipt != "ok" {
		var gas string
		if err := ethCall(ctx, url, "eth_estimateGas", &gas, map[string]string{"from": o.Operator, "to": o.Tx.To,
			"value": "0x" + hexOf(o.Tx.Value), "data": o.Tx.Data}); err != nil {
			o.Problem = "the chain refuses it: " + err.Error()
		}
	}
	return o
}

// buildTx runs the kind's tx command in the node's pod (the node's keys sign the proof).
func (s *Server) buildTx(ctx context.Context, jc *joinCtx) (*regTx, error) {
	var args []string
	for _, a := range jc.j.Tx {
		x, err := render(a, map[string]any{"Operator": jc.rec.Operator, "Home": jc.c.Spec.Home, "Vars": jc.c.Spec.Vars, "Name": jc.n.Name})
		if err != nil {
			return nil, err
		}
		args = append(args, x)
	}
	out, err := s.execIn(ctx, jc.n.Namespace, jc.n.Name+"-0", "node", args)
	if err != nil {
		return nil, err
	}
	var tx regTx
	if err := json.Unmarshal(out, &tx); err != nil {
		return nil, fmt.Errorf("unexpected output: %.200s", out)
	}
	if !hexAddr.MatchString(tx.To) || !hexData.MatchString(tx.Data) || !decimal.MatchString(tx.Value) {
		return nil, fmt.Errorf("unexpected transaction: %+v", tx)
	}
	return &tx, nil
}

// chainRPC: the JSON-RPC address of a synced node (a non-signer first), for the chain's state.
func (s *Server) chainRPC(ctx context.Context, jc *joinCtx) (string, error) {
	i := slices.IndexFunc(jc.c.Spec.Ports, func(p v1.Port) bool { return p.Name == jc.j.RPC })
	if i < 0 {
		return "", fmt.Errorf("the chain has no port %s", jc.j.RPC)
	}
	var nl v1.NodeList
	if err := s.c.List(ctx, &nl, client.InNamespace(jc.n.Namespace)); err != nil {
		return "", err
	}
	slices.SortStableFunc(nl.Items, func(a, b v1.Node) int {
		return boolInt(jc.c.Spec.Roles[a.Spec.Role].Signer) - boolInt(jc.c.Spec.Roles[b.Spec.Role].Signer)
	})
	for _, n := range nl.Items {
		if n.Status.Phase == "Running" && n.Status.Fields[jc.j.After.Field] == jc.j.After.Value {
			return nodeURL(n.Name, n.Namespace, jc.c.Spec.Ports[i].Port), nil
		}
	}
	return "", fmt.Errorf("no synced node to ask the chain")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func ethCall(ctx context.Context, url, method string, out any, params ...any) error {
	if params == nil {
		params = []any{}
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var r struct {
		Result json.RawMessage
		Error  *struct{ Message string }
	}
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if r.Error != nil {
		return fmt.Errorf("%s", r.Error.Message)
	}
	return json.Unmarshal(r.Result, out)
}

func hexInt(h string) *big.Int {
	n, _ := new(big.Int).SetString(strings.TrimPrefix(h, "0x"), 16)
	if n == nil {
		return new(big.Int)
	}
	return n
}

func hexOf(dec string) string {
	n, _ := new(big.Int).SetString(dec, 10)
	return n.Text(16)
}

// execIn runs a command in a node's pod, container "node".
func (s *Server) execIn(ctx context.Context, ns, pod, container string, cmd []string) ([]byte, error) {
	req := s.cs.CoreV1().RESTClient().Post().Resource("pods").Namespace(ns).Name(pod).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{Container: container, Command: cmd, Stdout: true, Stderr: true}, scheme.ParameterCodec)
	ex, err := remotecommand.NewWebSocketExecutor(s.cfg, "GET", req.URL().String())
	if err != nil {
		return nil, err
	}
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := ex.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &out, Stderr: &errb}); err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// tool runs script (sh, args as $1...) in the kind's tool image, the node's operator key at /k/key.
func (s *Server) tool(ctx context.Context, jc *joinCtx, script string, args ...string) (string, error) {
	sec := jc.n.Name + "-operator"
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{GenerateName: jc.n.Name + "-tool-", Namespace: jc.n.Namespace, Labels: map[string]string{"app": "node-man-tool"}},
		Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{Name: "run", Image: jc.j.Tool, Command: append([]string{"sh", "-c", script, "sh"}, args...),
				VolumeMounts: []corev1.VolumeMount{{Name: "k", MountPath: "/k", ReadOnly: true}}}},
			Volumes: []corev1.Volume{{Name: "k", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: sec}}}}},
	}
	return s.runPod(ctx, pod)
}

// send: node-man's kept key sends the register transaction (cast waits for the receipt).
func (s *Server) send(ctx context.Context, jc *joinCtx, o joinOut) error {
	if !o.Keep {
		return fmt.Errorf("node-man keeps no operator key for this node")
	}
	if !o.ready() {
		return fmt.Errorf("not ready: synced %v, funded %v, registered %q, transaction %s %s", o.Synced, o.Funded, o.Status, o.Receipt, o.Problem)
	}
	url, err := s.chainRPC(ctx, jc)
	if err != nil {
		return err
	}
	out, err := s.tool(ctx, jc, `cast send --json --private-key "$(cat /k/key)" --rpc-url "$1" --value "$2" "$3" "$4"`, url, o.Tx.Value, o.Tx.To, o.Tx.Data)
	if err != nil {
		return fmt.Errorf("%v: %s", err, lastLine(out))
	}
	var rc struct{ TransactionHash, Status string }
	if err := json.Unmarshal([]byte(lastLine(out)), &rc); err != nil || !hexHash.MatchString(rc.TransactionHash) {
		return fmt.Errorf("unexpected output: %s", lastLine(out))
	}
	jc.rec.Hash, jc.rec.Error = rc.TransactionHash, ""
	log.Printf("%s/%s: register transaction %s sent from %s, status %s", jc.n.Namespace, jc.n.Name, rc.TransactionHash, o.Operator, rc.Status)
	if err := s.saveJoin(ctx, jc); err != nil {
		return err
	}
	if rc.Status != "0x1" { // the caller records it (the loop stops sending on its own)
		return fmt.Errorf("the register transaction %s failed on the chain", rc.TransactionHash)
	}
	return nil
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// joinLoop: nodes whose kept key sends on its own, once synced and funded.
func (s *Server) joinLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
		var nl v1.NodeList
		if s.c.List(ctx, &nl) != nil {
			continue
		}
		for _, n := range nl.Items {
			var rec joinRec
			if json.Unmarshal([]byte(n.Annotations[joinAnnot]), &rec) != nil || !rec.Keep || !rec.Auto {
				continue
			}
			jc, err := s.joinOf(ctx, n.Namespace, n.Name)
			if err != nil {
				continue
			}
			if o := s.joinState(ctx, jc); o.ready() {
				if err := s.send(ctx, jc, o); err != nil {
					log.Printf("%s/%s: register: %v", n.Namespace, n.Name, err)
					jc.rec.Error, jc.rec.Auto = err.Error(), false // a person looks before it tries again
					s.saveJoin(ctx, jc)
				}
			}
		}
	}
}

func (s *Server) getJoin(w http.ResponseWriter, r *http.Request) {
	jc, err := s.joinOf(r.Context(), r.PathValue("ns"), r.PathValue("name"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, s.joinState(r.Context(), jc), nil)
}

// setJoin: the operator key node-man keeps: Keep "new" or "import" (Key: hex private key). Only
// Auto: switch sending on its own.
func (s *Server) setJoin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Keep, Key string
		Auto      *bool
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	jc, err := s.joinOf(ctx, r.PathValue("ns"), r.PathValue("name"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	if f := jc.n.Status.Fields[jc.j.Status]; f != "" {
		bad(w, "already registered ("+f+")")
		return
	}
	switch {
	case in.Keep == "new" || in.Keep == "import":
		key := strings.TrimPrefix(strings.TrimSpace(in.Key), "0x")
		if in.Keep == "new" {
			b := make([]byte, 32)
			rand.Read(b) // ponytail: not checked against the curve order, odds 1 in 2^128
			key = hex.EncodeToString(b)
		} else if _, err := hex.DecodeString(key); err != nil || len(key) != 64 {
			bad(w, "the key: 64 hex characters")
			return
		}
		// A kept key is never replaced: it may hold a bond (the Secret outlives its Node). Again
		// "new" uses it; another key to import is refused.
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: jc.n.Name + "-operator", Namespace: jc.n.Namespace,
			Labels: map[string]string{"node-man.io/operator-key": "true"}}, Data: map[string][]byte{"key": []byte(key)}}
		if err := s.c.Create(ctx, sec); apierrors.IsAlreadyExists(err) {
			old := &corev1.Secret{}
			if err := s.c.Get(ctx, client.ObjectKeyFromObject(sec), old); err != nil {
				reply(w, nil, err)
				return
			}
			if in.Keep == "import" && !strings.EqualFold(strings.TrimSpace(string(old.Data["key"])), key) {
				bad(w, "node-man already keeps an operator key for "+jc.n.Name+" (it may hold a bond): download the node's keys, then delete Secret "+sec.Name+" by hand to use another")
				return
			}
		} else if err != nil {
			reply(w, nil, err)
			return
		}
		out, err := s.tool(ctx, jc, `cast wallet address --private-key "$(cat /k/key)"`)
		if a := lastLine(out); err != nil || !hexAddr.MatchString(a) {
			reply(w, nil, fmt.Errorf("address of the key: %v %s", err, a))
			return
		}
		jc.rec = joinRec{Operator: lastLine(out), Keep: true, Auto: in.Auto != nil && *in.Auto}
	case in.Auto != nil:
		if !jc.rec.Keep {
			bad(w, "only a key node-man keeps sends on its own")
			return
		}
		jc.rec.Auto, jc.rec.Error = *in.Auto, ""
	default:
		bad(w, "Keep: new or import")
		return
	}
	reply(w, "ok", s.saveJoin(ctx, jc))
}

func (s *Server) joinSend(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	jc, err := s.joinOf(ctx, r.PathValue("ns"), r.PathValue("name"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	if err := s.send(ctx, jc, s.joinState(ctx, jc)); err != nil {
		bad(w, err.Error())
		return
	}
	reply(w, "ok", nil)
}

// node: one node, its resource as YAML, what its page can do.
func (s *Server) node(w http.ResponseWriter, r *http.Request) {
	ctx, ns, name := r.Context(), r.PathValue("ns"), r.PathValue("name")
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
	k, err := loadKind(kindOf(c))
	if err != nil {
		reply(w, nil, err)
		return
	}
	n.ManagedFields = nil
	y, _ := yaml.Marshal(n)
	spec, _ := yaml.Marshal(n.Spec)
	var op corev1.Secret
	kept := s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name + "-operator"}, &op) == nil
	// setup only for a validator joining the running chain: genesis and moved validators (keys
	// imported) are registered already
	join := len(k.Net.Join.Tx) > 0 && k.Net.Join.Role == n.Spec.Role && (n.Annotations[joinAnnot] != "" || n.Spec.Keys == "")
	reply(w, map[string]any{"node": infoOf(&n), "yaml": string(y), "spec": string(spec), "signer": c.Spec.Roles[n.Spec.Role].Signer,
		"join": join, "keys": slices.Sorted(maps.Keys(k.Net.Import)),
		"operatorKey": kept, "genesisOperator": s.genesisOperator(ctx, ns, name) != nil, "relay": n.Annotations[relayAnnot],
		"transfer": s.transferInfo(ctx, &n)}, nil)
}

// setNodeSpec: the node's spec, edited as YAML; the operator applies it. Chain, role and server
// stay (Move changes the server).
func (s *Server) setNodeSpec(w http.ResponseWriter, r *http.Request) {
	var in struct{ YAML string }
	if !readJSON(w, r, &in) {
		return
	}
	var n v1.Node
	if err := s.c.Get(r.Context(), client.ObjectKey{Namespace: r.PathValue("ns"), Name: r.PathValue("name")}, &n); err != nil {
		reply(w, nil, err)
		return
	}
	var spec v1.NodeSpec
	if err := yaml.UnmarshalStrict([]byte(in.YAML), &spec); err != nil {
		bad(w, err.Error())
		return
	}
	if why := transferBusy(&n); why != "" {
		bad(w, why)
		return
	}
	if spec.Chain != n.Spec.Chain || spec.Role != n.Spec.Role || spec.Host != n.Spec.Host {
		bad(w, "chain, role and server stay: for another server use Move, for another role add a node")
		return
	}
	if spec.Storage != n.Spec.Storage {
		bad(w, "the disk size is set when the node is made: to grow it, add a bigger node and delete this one")
		return
	}
	var c v1.Chain
	if s.c.Get(r.Context(), client.ObjectKey{Namespace: n.Namespace, Name: n.Spec.Chain}, &c) == nil && c.Spec.Roles[n.Spec.Role].Signer && spec.Keys != n.Spec.Keys {
		bad(w, "a validator's keys stay: another node's keys here would sign twice and get slashed")
		return
	}
	n.Spec = spec
	reply(w, "ok", s.c.Update(r.Context(), &n))
}

// nodeKeys: the node's key files (the kind's import list, from its pod) and a kept operator key,
// as .tar.gz, after the password and code.
func (s *Server) nodeKeys(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	if !s.a.recheck(w, r, in.Password, in.Code) {
		return
	}
	ctx, ns, name := r.Context(), r.PathValue("ns"), r.PathValue("name")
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
	files := map[string][]byte{}
	for f, path := range k.Net.Import {
		if b, err := s.execIn(ctx, ns, name+"-0", "node", []string{"cat", c.Spec.Home + "/" + path}); err == nil {
			files[name+"/"+f] = b
		}
	}
	var op corev1.Secret
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name + "-operator"}, &op) == nil {
		files[name+"/operator.key"] = op.Data["key"]
	} else if b := s.genesisOperator(ctx, ns, name); b != nil {
		files[name+"/operator.key"] = b
	}
	if len(files) == 0 {
		bad(w, "no keys: the node must be running to read them")
		return
	}
	b, err := tgz(files)
	if err != nil {
		reply(w, nil, err)
		return
	}
	log.Printf("keys of %s/%s exported (%d files) to %s", ns, name, len(files), clientIP(r))
	attachment(w, "application/gzip", name+"-keys.tar.gz")
	w.Write(b)
}

var nodeURL = func(name, ns string, port int32) string { return fmt.Sprintf("http://%s.%s.svc:%d", name, ns, port) } // tests: a fake chain

// optionalProbes: a network made before probes could be optional gets the flags of its kind
// (same URL), so a new validator's status probe does not hold it at Starting (and with it rolling
// upgrades, which wait for every node to run).
func (s *Server) optionalProbes(ctx context.Context, c *v1.Chain, k *kind) error {
	changed := false
	for i, p := range c.Spec.Probes {
		for _, kp := range k.Chain.Spec.Probes {
			if kp.URL == p.URL && kp.Optional && !p.Optional {
				c.Spec.Probes[i].Optional, changed = true, true
			}
		}
	}
	if !changed {
		return nil
	}
	return s.c.Update(ctx, c)
}

func (s *Server) profileOf(ctx context.Context, ns string) string {
	var o corev1.Namespace
	s.c.Get(ctx, client.ObjectKey{Name: ns}, &o)
	return o.Labels["node-man.io/network"]
}

// removeKey: once the validator is on the chain, its kept operator key leaves the cluster (after
// the password and code); the person keeps it in a cold wallet and manages the validator in the
// explorer. Download the node's keys first: this is the only copy node-man had.
func (s *Server) removeKey(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	if !s.a.recheck(w, r, in.Password, in.Code) {
		return
	}
	ctx := r.Context()
	jc, err := s.joinOf(ctx, r.PathValue("ns"), r.PathValue("name"))
	if err != nil {
		reply(w, nil, err)
		return
	}
	if jc.n.Status.Fields[jc.j.Status] == "" {
		bad(w, "not on the chain yet: the key still has to send the bond")
		return
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: jc.n.Name + "-operator", Namespace: jc.n.Namespace}}
	if err := s.c.Delete(ctx, sec); err != nil && !apierrors.IsNotFound(err) {
		reply(w, nil, err)
		return
	}
	jc.rec.Keep, jc.rec.Auto, jc.rec.Removed = false, false, true
	log.Printf("%s/%s: operator key %s removed from the cluster by %s", jc.n.Namespace, jc.n.Name, jc.rec.Operator, clientIP(r))
	reply(w, "ok", s.saveJoin(ctx, jc))
}

// genesisOperator: a genesis validator's operator key (hex), kept in network-keys when the
// network was made here; nil for others.
func (s *Server) genesisOperator(ctx context.Context, ns, name string) []byte {
	var sec corev1.Secret
	if s.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "network-keys"}, &sec) != nil {
		return nil
	}
	return sec.Data[name+".operator.key"]
}

// removeGenesisOperator: a genesis validator's operator key out of network-keys, after the
// password and a code again (the person has their own copy: the dashboard asks them to confirm).
// Rewards, unjail and exit are then done from their wallet.
func (s *Server) removeGenesisOperator(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password, Code string }
	if !readJSON(w, r, &in) {
		return
	}
	if !s.a.recheck(w, r, in.Password, in.Code) {
		return
	}
	ctx, ns, name := r.Context(), r.PathValue("ns"), r.PathValue("name")
	if s.genesisOperator(ctx, ns, name) == nil {
		bad(w, "no operator key of "+name+" is stored here")
		return
	}
	p, _ := json.Marshal(map[string]any{"data": map[string]any{name + ".operator.key": nil}})
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "network-keys", Namespace: ns}}
	if err := s.c.Patch(ctx, sec, client.RawPatch("application/merge-patch+json", p)); err != nil {
		reply(w, nil, err)
		return
	}
	log.Printf("%s/%s: genesis operator key removed from the cluster by %s", ns, name, clientIP(r))
	reply(w, "ok", nil)
}
