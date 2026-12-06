# node-man

Runs blockchain nodes on Kubernetes (k3s across your own servers). It knows no chain: a `Chain`
resource describes how to run one chain's node software, and a `Node` resource is one node of it.
Nira Chain is the first (`chains/nira`).

```
kubectl get nodes.node-man.io
NAME       CHAIN   ROLE        HOST   PHASE     HEIGHT   PEERS   HELD          AGE
val0       nira    validator   vps1   Running   193      5                     25m
val1       nira    validator   vps2   Held      105      5       exit code 3   24m
archive0   nira    archive     vps1   Running   203      5                     25m
```

## How it works

- **Operator** (`node-man operator`, one per cluster). For each Node it makes a StatefulSet (one
  pod, never more: two copies of a validator double-sign), a Service and the node's config. It
  keeps the chain's peer list, carries hold, release and restart to the node, and fills the Node
  status from the chain's probes.
- **Supervisor** (`node-man supervise`, the main process of every node pod, copied in by an init
  container, so any image works). It makes the node's home once: from a keys Secret, or with the
  chain's `init` command plus the genesis. Before every start it merges the chain's settings into
  the config files. It starts the node again after it stops, except after a `holdExitCodes` exit
  (a double-sign guard, say): then it holds until released. The hold survives pod restarts. It
  serves `GET /state` and `POST /hold|/release|/restart|/peers` on port 9900 to the operator,
  and `GET /snapshot` to new nodes of the chain (see Security).
- **Peering.** The `identity` command gives each node's network ID; the operator formats every
  node with `peers.format` and sends the list to each supervisor (`{{.Peers}}` in `start`). A
  node that started with no peers restarts once when they become known.
- **Status.** `probes` GET JSON from the node and keep fields by dot path. A later probe's URL
  can use an earlier one's fields (Nira: consensus address from `/status`, then the validator by
  that address from the chain's REST API). The fields appear in the Node status, and in
  `kubectl get` and the dashboard.

No liveness probe: restarts are the supervisor's decision, never Kubernetes'.

## Install

```bash
kubectl apply -f deploy/crds -f deploy/operator.yaml
```

Image: `docker build -t ghcr.io/nnlgsakib/node-man:<tag> .` (operator and supervisor in one static
binary). `deploy/operator.yaml` names it twice: the operator's image and `NODE_MAN_IMAGE`.

## A chain

`chains/nira/chain.yaml` is the reference. The fields:

| Field | Use |
|---|---|
| `image`, `home`, `fsGroup` | node software, data directory (on the volume), its group |
| `vars` | free values for templates (`{{.Vars.chainId}}`) |
| `init` | makes a new home for a node without a keys Secret |
| `genesis` | `path` in the home; from `configMap` (key `genesis.json`) or `url` |
| `identity` | prints the node's network ID |
| `start` | runs the node; `{{.Peers}}` is the peer list |
| `files` | TOML merged into config files before each start (templated) |
| `ports`, `readiness` | ports (names used by Node `public`); pod readiness HTTP GET |
| `peers` | `format` of one peer (`.Name .Host .Fields`), `separator` |
| `probes` | `url` (`.Host .Fields`), `fields` (name: dot path), `roles` |
| `holdExitCodes` | exit codes that hold the node |
| `roles` | per role: extra `args`, `files`, `storage`; `onStuck`; `signer: true` for validators |
| `upgrades` | new node software, see Upgrades |
| `snapshot` | what a snapshot holds and which roles serve one, see Snapshots |
| `resources`, `storage` | defaults |

Templates are Go `text/template`; they see `.Name .Role .Namespace .Home .Vars`.

A new chain = a new `chains/<name>/chain.yaml`. No code, unless it needs something these fields
cannot say.

## Nodes

```yaml
apiVersion: node-man.io/v1alpha1
kind: Node
metadata: {name: val0}
spec:
  chain: nira
  role: validator          # a key of the chain's roles
  host: vps2               # server; its data stays there
  keys: nira-val0          # Secret with home.tgz (tar of the home); omit to use the chain's init
  public: [p2p]            # port names opened on the server's own IP
  args: [--p2p.external-address, "203.0.113.2:26656"]
  storage: 100Gi
  image: ...               # this node only (upgrade one at a time)
  hold: false              # true: keep the node software stopped (maintenance)
  bootstrap: {from: rpc0}  # new node: start from this node's data (or {url: https://...tar.gz})
```

Keys Secret from a home directory: `tar czf home.tgz -C <home> config data` then
`kubectl create secret generic nira-val0 --from-file=home.tgz`. Only for nodes whose keys exist
already (genesis validators); a new validator makes its keys in the cluster.

## Operations

| Do | How |
|---|---|
| maintenance stop | `spec.hold: true` (status `Held: maintenance`); `false` starts it again |
| release a guard hold (`exit code 3`) | stop the other copy first, then `kubectl annotate node.node-man.io val1 node-man.io/release=now` |
| restart the node software | `kubectl annotate node.node-man.io val1 node-man.io/restart=now` |
| change settings | edit the Chain; each node takes them at its next start (restart annotation) |
| upgrade the chain | add to the Chain's `upgrades` (see Upgrades) |
| upgrade or pin one node | `spec.image` on that Node (wins over `upgrades`) |
| logs | `kubectl logs val1-0` or the dashboard |


## Upgrades

```yaml
upgrades:
  - {name: v1.0.1, image: nirachain/nirad:v1.0.1, mode: rolling}
  - {name: v2, image: nirachain/nirad:v2, mode: at-height, height: 99999}
```

- `rolling`: now, one node at a time. Non-signers first, then validators, each alone. A node is
  switched only while every other node (not held) is `Running` and not behind, and at least
  `stuckAfter` (1 min minimum) after the last switch. For releases that keep consensus, or
  software that carries its fork height itself.
- `at-height`: each node switches when its progress field reaches `height`; for software that
  halts at an upgrade height. Cosmos `x/upgrade` (Nira): a plan at height H halts the old
  software at H, so `height: H-1` (the last block it makes). All nodes switch about together:
  the chain has halted there anyway.

The last entry that applies wins; keep them in release order. A Node's `spec.image` pins that node.
`kubectl get nodes.node-man.io -o wide` shows each node's image and the upgrade it still waits for;
each switch is a Kubernetes event (`reason: Upgrade`).

## Snapshots

```yaml
snapshot: {paths: [data], exclude: [data/priv_validator_state.json], roles: [full, rpc, archive]}
```

A new Node with `bootstrap: {from: rpc0}` makes its home (keys Secret or `init`), then copies
`paths` from rpc0 before its first start. The serving node stops for the copy (held `snapshot`, a
short alert) and starts again. Validators (`signer: true`) never serve. `exclude` keeps the new
node's own signing state: a validator never takes another node's `priv_validator_state.json`.
`bootstrap: {url: ...}` takes a `.tar.gz` of the same paths instead.

## Security

- The supervisor's port (9900) needs a token for everything. Each node has its own control
  token (only the operator has it); new nodes get the chain's snapshot token, which is good only
  for `GET /snapshot`. Tokens are HMAC-SHA256 of the operator's key (Secret `node-man-key` in
  `node-man`, made on first start) and live in Secret `<node>-node-man-auth`.
- A NetworkPolicy per node: the chain's ports are open; 9900 only from the operator and the
  chain's own nodes. (k3s enforces NetworkPolicy by default.)
- The operator may create and patch Secrets but not read or list them (validator keys are
  Secrets); it reads only its own key.

Tested: from another namespace 9900 does not answer; from a pod posing as a chain node, no or
wrong token gives 401; the chain's RPC stays open.

## Dashboard

Headlamp with the node-man plugin (sidebar **node-man**: Nodes, Chains):

```bash
helm repo add headlamp https://kubernetes-sigs.github.io/headlamp/
helm upgrade --install headlamp headlamp/headlamp -n kube-system -f deploy/headlamp/values.yaml
```

- Nodes: phase, height, peers, hold, image, the upgrade it waits for, alerts. A node's page adds
  its status fields, events and a link to its pod (logs, shell), and the actions: maintenance
  stop / end maintenance, restart, and release (only for a guard hold, with the double-sign
  warning). Each asks first.
- Chains: image, health, snapshots, upgrades, and the chain's nodes.

Logins: `deploy/headlamp/user.yaml` makes a team member's account (edit the name) that sees
chains, nodes, pods, logs and events and may run the node actions, nothing else (no Secrets, no
shell). `kubectl -n node-man create token <name> --duration=720h` gives the token to paste.

## Health and alerts

Chain fields:

```yaml
health: {progress: height, stuckAfter: 2m, diskPercent: 85}
alerts:
  - {field: validatorStatus, values: [jailed, exiting, unbonding, tombstoned]}
roles:
  rpc: {onStuck: restart}      # validators: leave empty (alert only, a person decides)
```

| Alert | When |
|---|---|
| `held: <reason>` | held by an exit code (or a manual hold with a reason); maintenance holds do not alert |
| `down: node software not running` / `node unreachable` | for `stuckAfter`; unreachable = pod or server gone |
| `stuck: <progress> not moving at <value>` | behind the other nodes AND not moving, both for `stuckAfter`; restarted once per `stuckAfter` if the role says `onStuck: restart` |
| `chain stalled: ...` | no node moved for `stuckAfter`; one alert (first node by name), **no restarts**: a halted chain has its own recovery |
| `<field> = <value>` | a status field matches an alert rule |
| `disk over N% full` | the node's volume |

A node that does not stop on SIGTERM is killed after 30 s. Each alert is sent once when it starts
(FIRING) and once when it ends (RESOLVED), and also recorded as a Kubernetes event on the Node.

Where alerts go: Secret `node-man-alerts` in namespace `node-man` (the operator restarts to read it):

```bash
# Telegram
kubectl -n node-man create secret generic node-man-alerts \
  --from-literal=NODE_MAN_ALERT_URL=https://api.telegram.org/bot<token>/sendMessage \
  --from-literal=NODE_MAN_ALERT_BODY='{"chat_id":"<chat id>","text":{{json .Text}}}'
# Discord
kubectl -n node-man create secret generic node-man-alerts \
  --from-literal=NODE_MAN_ALERT_URL=https://discord.com/api/webhooks/<id>/<token> \
  --from-literal=NODE_MAN_ALERT_BODY='{"content":{{json .Text}}}'
kubectl -n node-man rollout restart deploy/node-man
```

Upgrading node-man: the operator takes a new image at once; node pods keep the supervisor they
started with until they restart (`kubectl delete pod <node>-0`, one validator at a time). When a
node-man release changes the pod template (as the token mount did), every node restarts at once
and the chain pauses for about a minute.

## Test cluster

`test/compose.yml`: three k3s "servers" in Docker. Load images with
`docker save <img> | docker exec -i nira-k3s-vps1-1 ctr -n k8s.io images import -` (each server),
kubectl from `alpine/k8s` on network `nira-k3s_default` with the kubeconfig in volume
`nira-k3s_kube`.

Rehearsed 2026-12-06 with Nira: 4 genesis validators from keys Secrets, an RPC node and an
archive node made by `init`, over 3 servers. Peering, validator status from the STAKING contract,
maintenance hold, a copy of a validator key (both copies held with exit code 3, the chain
went on, release by annotation), a frozen RPC node (stuck alert, restart, SIGKILL, back in sync)
and a chain stall from holding 2 of 4 validators (one alert, no restarts) all worked. Then: the
token and NetworkPolicy checks above; a rolling upgrade (archive0, rpc0, then val0..val3, one a
minute, blocks all the way); a new full node from rpc0's snapshot (first block 2765, not 1); an
at-height upgrade (all nodes switched at the height, short pause, chain went on); the dashboard
with a limited login (lists, node and chain pages, restart, maintenance stop and end).

## Next

1. ~~Faults and alerts~~ (done).
2. ~~Upgrades and snapshots; supervisor port secured~~ (done).
3. ~~Dashboard plugin (Headlamp) with node actions~~ (done).
4. Explorer, HTTPS endpoints and monitoring for a chain.
