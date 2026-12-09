// Package v1alpha1: node-man's resources. A Chain says how to run one blockchain's node software
// (nothing chain-specific lives in node-man's code); a Node is one node of that chain.
//
// +kubebuilder:object:generate=true
// +groupName=node-man.io
package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	GroupVersion  = schema.GroupVersion{Group: "node-man.io", Version: "v1alpha1"}
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}
	AddToScheme   = SchemeBuilder.AddToScheme
)

func init() { SchemeBuilder.Register(&Chain{}, &ChainList{}, &Node{}, &NodeList{}) }

// Templates ({{...}}, Go text/template) in init, identity, start, genesis.url and files see:
// .Name .Role .Namespace .Home .Vars (Chain vars) and, in start, .Peers.

// ChainSpec: how to run a node of this chain.
type ChainSpec struct {
	// Node software image (a Node may override it).
	Image string `json:"image"`
	// Data directory in the container, on the node's volume. Default /data.
	Home string `json:"home,omitempty"`
	// Group owning the volume (the image's user group).
	FSGroup *int64 `json:"fsGroup,omitempty"`
	// Free values for the templates, e.g. chainId.
	Vars map[string]string `json:"vars,omitempty"`
	// Makes a new home when a Node has no keys Secret, e.g. [nirad, init, "{{.Name}}", --home, "{{.Home}}"].
	Init []string `json:"init,omitempty"`
	// Where the genesis goes, and from where.
	Genesis *Genesis `json:"genesis,omitempty"`
	// Prints the node's network identity (used for peering), e.g. [nirad, comet, show-node-id, --home, "{{.Home}}"].
	Identity []string `json:"identity,omitempty"`
	// Runs the node.
	Start []string `json:"start"`
	// Settings merged into the node's config files before every start.
	Files []File `json:"files,omitempty"`
	Ports []Port `json:"ports,omitempty"`
	// Pod readiness: HTTP GET that answers 2xx when the node serves.
	Readiness *HTTPGet `json:"readiness,omitempty"`
	// How nodes find each other.
	Peers *Peers `json:"peers,omitempty"`
	// Status read from the running node.
	Probes []Probe `json:"probes,omitempty"`
	// Exit codes after which the node stays stopped (held) until released, e.g. a double-sign guard.
	HoldExitCodes []int32 `json:"holdExitCodes,omitempty"`
	// Per-role additions (validator, full, archive, rpc, seed, ...).
	Roles     map[string]Role             `json:"roles,omitempty"`
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// Default volume size, e.g. 100Gi.
	Storage string `json:"storage,omitempty"`
	// Stuck and disk detection.
	Health *Health `json:"health,omitempty"`
	// Status fields whose values raise an alert.
	Alerts []AlertRule `json:"alerts,omitempty"`
	// New node software, in release order; the last one that applies wins.
	Upgrades []Upgrade `json:"upgrades,omitempty"`
	// What a node's snapshot holds, for new nodes to start from (Node bootstrap).
	Snapshot *Snapshot `json:"snapshot,omitempty"`
	// Public endpoints: each a Service over the ready nodes of one role, and an HTTPS Ingress.
	Endpoints []Endpoint `json:"endpoints,omitempty"`
	// For the endpoints' Ingresses: class and annotations (the TLS certificate resolver, say).
	Ingress *Ingress `json:"ingress,omitempty"`
	// Filters in front of public ports (run by the supervisor): an endpoint on a guarded port
	// reaches its nodes through the guard.
	Guards []Guard `json:"guards,omitempty"`
}

// Guard: a proxy in front of one port. JSON-RPC requests (one or a batch) are checked by method;
// other requests by URL path (CometBFT's /unsafe_flush_mempool, say). WebSocket upgrades pass
// (their messages are not checked: serve them only from nodes without risky APIs).
type Guard struct {
	// The chain port it guards.
	Port string `json:"port"`
	// The port it listens on.
	Listen int32 `json:"listen"`
	// Method or path prefixes allowed; empty: all but Deny.
	Allow []string `json:"allow,omitempty"`
	// Method or path prefixes refused.
	Deny []string `json:"deny,omitempty"`
	// Most requests in one JSON-RPC batch (default 20).
	MaxBatch int `json:"maxBatch,omitempty"`
	// Largest request body in bytes (default 1 MiB).
	MaxBody int64 `json:"maxBody,omitempty"`
}

type Endpoint struct {
	Name string `json:"name"`
	// Public host name, e.g. rpc.testnet.example.org.
	Host string `json:"host"`
	Role string `json:"role"`
	// One of the chain's port names.
	Port string `json:"port"`
}

type Ingress struct {
	ClassName   string            `json:"className,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type Upgrade struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// rolling: now, one node at a time (signers last), each only while every other node is
	// healthy; for changes that keep consensus, or software that knows its fork height itself.
	// at-height: each node when its progress field reaches height; for software that halts there.
	// +kubebuilder:validation:Enum=rolling;at-height
	Mode string `json:"mode"`
	// at-height: the last height the old software makes (Cosmos x/upgrade: plan height - 1).
	Height int64 `json:"height,omitempty"`
}

type Snapshot struct {
	// Paths in the home it copies. Default [data].
	Paths []string `json:"paths,omitempty"`
	// Paths in the home it leaves out (a node's own signing state, say).
	Exclude []string `json:"exclude,omitempty"`
	// Roles whose nodes serve snapshots (briefly stopping for it). Validators never do.
	Roles []string `json:"roles"`
	// How often a snapshot goes to the storage of Settings (a Go duration, e.g. 24h); empty: never.
	Every string `json:"every,omitempty"`
	// How many snapshots the storage keeps (default 3).
	Keep int `json:"keep,omitempty"`
}

// Bootstrap: where a new node's data comes from, instead of syncing from the start.
type Bootstrap struct {
	// A node of the same chain serving snapshots.
	From string `json:"from,omitempty"`
	// Or a .tar.gz of the snapshot paths.
	URL string `json:"url,omitempty"`
	// The URL's SHA-256 (hex): a download that differs is refused.
	SHA256 string `json:"sha256,omitempty"`
}

type Health struct {
	// Status field that must keep changing, e.g. height.
	Progress string `json:"progress"`
	// A node whose progress field has not changed this long is stuck. Default 2m.
	StuckAfter *metav1.Duration `json:"stuckAfter,omitempty"`
	// Alert when the volume is this full (percent). Default 85.
	DiskPercent int32 `json:"diskPercent,omitempty"`
}

type AlertRule struct {
	Field  string   `json:"field"`
	Values []string `json:"values"`
}

type Genesis struct {
	// Path in the home, e.g. config/genesis.json.
	Path string `json:"path"`
	// ConfigMap (key genesis.json) holding it, or a URL.
	ConfigMap string `json:"configMap,omitempty"`
	URL       string `json:"url,omitempty"`
}

type File struct {
	// Path in the home, e.g. config/app.toml.
	Path string `json:"path"`
	// TOML merged into the file (keys set here win).
	TOML string `json:"toml"`
}

type Port struct {
	Name string `json:"name"`
	Port int32  `json:"port"`
}

type HTTPGet struct {
	Port int32  `json:"port"`
	Path string `json:"path"`
}

type Peers struct {
	// One peer, from its node: data .Name .Host (its Service name) .IP (its Service IP, no DNS needed)
	// .Fields (its status fields; .Fields.id is the identity).
	Format string `json:"format"`
	// Joins the peers into .Peers. Default ",".
	Separator string `json:"separator,omitempty"`
}

// Probe: GET url (templated with .Host and .Fields, the fields read so far) and keep the
// fields at the given dot paths of the JSON answer as status fields.
type Probe struct {
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields"`
	// Only for these roles; empty: all.
	Roles []string `json:"roles,omitempty"`
	// A failure does not count against the node (a field there only later, say a validator before it registers).
	Optional bool `json:"optional,omitempty"`
}

type Role struct {
	Args    []string `json:"args,omitempty"`
	Files   []File   `json:"files,omitempty"`
	Storage string   `json:"storage,omitempty"`
	// restart: the operator restarts a stuck node (once per stuckAfter); empty: alert only.
	OnStuck string `json:"onStuck,omitempty"`
	// Signs blocks (a validator): upgraded last and alone, never serves snapshots.
	Signer bool `json:"signer,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`

type Chain struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ChainSpec `json:"spec"`
}

// +kubebuilder:object:root=true

type ChainList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Chain `json:"items"`
}

type NodeSpec struct {
	Chain string `json:"chain"`
	Role  string `json:"role"`
	// Kubernetes node (server) to run on; the data stays there.
	Host  string `json:"host,omitempty"`
	Image string `json:"image,omitempty"`
	// Secret with home.tgz: a ready home (keys, config) instead of Chain init.
	Keys    string `json:"keys,omitempty"`
	Storage string `json:"storage,omitempty"`
	// Port names opened on the server's own IP.
	Public []string `json:"public,omitempty"`
	// Extra start arguments.
	Args []string `json:"args,omitempty"`
	// Keep the node software stopped (maintenance). The pod stays.
	Hold bool `json:"hold,omitempty"`
	// Data for a new node (used once, when its home is made).
	Bootstrap *Bootstrap `json:"bootstrap,omitempty"`
}

type NodeStatus struct {
	// Pending, Starting, Running, Held, Down.
	Phase string `json:"phase,omitempty"`
	// Why it is held.
	Held     string            `json:"held,omitempty"`
	Restarts int32             `json:"restarts,omitempty"`
	LastExit *int32            `json:"lastExit,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`
	Updated  metav1.Time       `json:"updated,omitempty"`
	// Last value of the chain's progress field, and when it changed.
	Progress   string       `json:"progress,omitempty"`
	ProgressAt *metav1.Time `json:"progressAt,omitempty"`
	PhaseSince *metav1.Time `json:"phaseSince,omitempty"`
	// Since when another node's progress value is higher.
	BehindSince *metav1.Time `json:"behindSince,omitempty"`
	// Last restart by the operator because the node was stuck.
	StuckRestartAt *metav1.Time `json:"stuckRestartAt,omitempty"`
	// Alerts firing now.
	Alerts []string `json:"alerts,omitempty"`
	// Image the node runs, and the chain upgrade it still waits for.
	Image          string `json:"image,omitempty"`
	PendingUpgrade string `json:"pendingUpgrade,omitempty"`
	// The pod runs an older pod template; the operator restarts it when it is its turn.
	Outdated bool `json:"outdated,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Chain",type=string,JSONPath=`.spec.chain`
// +kubebuilder:printcolumn:name="Role",type=string,JSONPath=`.spec.role`
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.spec.host`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Height",type=string,JSONPath=`.status.fields.height`
// +kubebuilder:printcolumn:name="Peers",type=string,JSONPath=`.status.fields.peers`
// +kubebuilder:printcolumn:name="Held",type=string,JSONPath=`.status.held`
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.status.image`,priority=1
// +kubebuilder:printcolumn:name="Upgrade",type=string,JSONPath=`.status.pendingUpgrade`,priority=1
// +kubebuilder:printcolumn:name="Alerts",type=string,JSONPath=`.status.alerts`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

type Node struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              NodeSpec   `json:"spec"`
	Status            NodeStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type NodeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Node `json:"items"`
}
