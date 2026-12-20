# node-man

Runs blockchain nodes on Kubernetes (k3s across your own servers). It knows no chain: a `Chain`
resource describes how to run one chain's node software, and a `Node` resource is one node of it.
Nira Chain is the first (`chains/nira`).

**Setting it up and using it: [docs/guide.md](docs/guide.md)** (first server, dashboard, adding servers,
networks, nodes, endpoints, explorer, upgrades, alerts, troubleshooting). This README is the
reference for how it works and for the `Chain` and `Node` fields.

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
- **Public access** (dashboard, Settings): public names reach Traefik by DNS to the edge server
  (Let's Encrypt), through a Cloudflare Tunnel (`cloudflared`, two replicas; node-man keeps the
  tunnel's routes and proxied CNAMEs in step, Traefik off the servers' ports) or as plain-HTTP test
  names. A bootstrap node without a public IP gets a relay (`node-man relay`, a host port on another
  server). Per-server firewall toggles drop closed public ports in the raw table, before Kubernetes'
  DNAT.

No liveness probe: restarts are the supervisor's decision, never Kubernetes'.

## Install

On a fresh Linux server, one script (k3s, node-man, the dashboard on your domain, the server's IP
or an SSH tunnel; it checks the server and asks first; docs/guide.md, section 3). On the server, as
root:

```bash
curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/install.sh | bash
```

From a PC instead: `bash install.sh --ssh root@203.0.113.1` (Linux, macOS) or
`powershell -ExecutionPolicy Bypass -File install.ps1 root@203.0.113.1` (Windows), with the release's
`install.sh`, `install.ps1` and `node-man.yaml` in one folder. To remove everything from a server:
`curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/uninstall.sh | bash`. To update
node-man (chains, explorers and faucets keep running):
`curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/update.sh | bash`.

On a cluster you have (pinned image; Releases below):

```bash
gh release download v0.5.10 -R nnlgsakib/node-man -p node-man.yaml
kubectl apply -f node-man.yaml
```

From the repo: `kubectl apply -f deploy/crds -f deploy/operator.yaml` (image `:latest`; set a version
tag in both places it is named, the operator's image and `NODE_MAN_IMAGE`).

All images (node-man, nirad, nira-gen, the explorer) are public on GHCR: servers pull them with no
login. The full setup, from an empty server: [docs/guide.md](docs/guide.md).

## Releases

Push a tag `v1.2.3` (`v1.2.3-rc.1`: a pre-release); GitHub Actions run the tests, then publish
(GHCR, images tagged `1.2.3`, `1.2`, `latest`):

| repo | images | release assets |
|---|---|---|
| node-man | `ghcr.io/nnlgsakib/node-man` | `node-man.yaml` (CRDs + operator, dashboard, pinned) |
| nira-node | `ghcr.io/nnlgsakib/nirad`, `nira-gen` (network generator) | `nirad` linux/amd64 + sha256 |
| nira-explorer | `ghcr.io/nnlgsakib/nira-blockscout`, `-frontend` | |

New node-man: apply the new `node-man.yaml`; the nodes roll one at a time (Rollout). New nirad:
an entry in the Chain's `upgrades` (Upgrades). CI (`ci.yml`) runs on pushes and pull requests.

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
| `peers` | `format` of one peer (`.Name .Host .IP .Fields`; `.IP` needs no cluster DNS), `separator` |
| `probes` | `url` (`.Host .Fields`), `fields` (name: dot path), `roles` |
| `holdExitCodes` | exit codes that hold the node |
| `roles` | per role: extra `args`, `files`, `storage`; `onStuck`; `signer: true` for validators |
| `upgrades` | new node software, see Upgrades |
| `snapshot` | what a snapshot holds, which roles serve one, `every`/`keep` for copies to the storage of Settings (S3), see Snapshots |
| `endpoints`, `ingress` | public HTTPS endpoints, see Public endpoints and HTTPS |
| `guards` | filters in front of public ports (`port`, `listen`, `allow`/`deny` method or path prefixes, `maxBatch`, `maxBody`): endpoints reach nodes through them |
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
  - {name: v1.0.1, image: ghcr.io/nnlgsakib/nirad:1.0.1, mode: rolling}
  - {name: v2, image: ghcr.io/nnlgsakib/nirad:2.0.0, mode: at-height, height: 99999}
```

- `rolling`: now, through the rollout below. For releases that keep consensus, or software that
  carries its fork height itself.
- `at-height`: each node switches when its progress field reaches `height`; for software that
  halts at an upgrade height. Cosmos `x/upgrade` (Nira): a plan at height H halts the old
  software at H, so `height: H-1` (the last block it makes). All nodes switch about together:
  the chain has halted there anyway.

The last entry that applies wins; keep them in release order. A Node's `spec.image` pins that node.
`kubectl get nodes.node-man.io -o wide` shows each node's image and the upgrade it still waits for.

### Rollout: no downtime

Kubernetes never restarts a node pod by itself (StatefulSets use `OnDelete`). Whenever a pod's
template changes (a new image, a new node-man release, changed Chain resources or ports), the
node shows `outdated` and the operator restarts the pods itself, one node of the chain at a time:

- non-signers first (by name), then validators, each alone;
- only while every other node (not held) is `Running` and not behind;
- at least `stuckAfter` (1 min minimum) after the previous restart, and not in the first minute
  after the operator starts (it first reads every node's state).

So at most one validator is ever down for a rollout: the chain keeps making blocks as long as
the others have more than 2/3 of the voting power (4 equal validators: yes). Held and stopped
nodes restart at once (they are down anyway); due `at-height` upgrades too. A node that is down
blocks the rollout, because restarting a validator then could stop the chain: fix it, or hold it
(`spec.hold`) to let the rollout go on. Each restart is an event (`reason: Rollout`).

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

`node-man ui`, in the release bundle (`deploy/ui.yaml`): one admin, password and authenticator
app. From it:

- **Servers**: add a VPS with its SSH password or key (used once, not stored; it installs the k3s
  agent and joins the cluster), see CPU, memory and disk (last hour), stop new nodes on one,
  remove an empty one.
- **Networks**: create one (devnet, testnet, mainnet profile; an admin wallet of yours, by address, or
  a new one kept in the cluster and downloadable; genesis and keys made inside the
  cluster, never leaving it), with its validators spread over servers and its RPC and archive
  nodes; delete one (typed name).
- **Nodes**: add in steps (role, server, setup per role, review); a new validator syncs, its
  operator key (made or pasted, kept only until it is on the chain) gets the bond, registers by
  itself and goes to a cold wallet after. Each node has a page: logs, restart, maintenance stop,
  release a safety stop, key and data download, spec as YAML, delete.
- **Explorer**: deploy, update, restart, remove; its indexing state.
- **Public endpoints**: addresses per role and port, Let's Encrypt, rate limit.
- **Software**: roll out a new image (one node at a time), schedule upgrades at a height.

```bash
kubectl apply -f deploy/ui.yaml                    # in node-man.yaml already
kubectl -n node-man logs deploy/node-man-ui        # setup token, printed once
# HTTPS at your domain: set the host in deploy/ui-ingress.yaml, then apply it
```

Open it, enter the setup token and a password, scan the QR code with an authenticator app. Then
in **Settings** give the cluster address (`https://<first server IP>:6443`) and the join token
(`/var/lib/rancher/k3s/server/node-token` on the first server) so new servers can join.

The dashboard runs as cluster-admin; keep it behind HTTPS. Sessions last 12 hours; 5 wrong logins
from one address lock it for 10 minutes. Lost the authenticator: remove `password` and `totp`
from Secret `node-man-ui`, restart the dashboard, set it up again.

The frontend (React, `internal/ui/web`) is built into the binary by the Dockerfile.
Step by step, with adding servers and every page: [docs/guide.md](docs/guide.md).

## Public endpoints and HTTPS

```yaml
ingress:
  annotations:
    traefik.ingress.kubernetes.io/router.entrypoints: websecure
    traefik.ingress.kubernetes.io/router.tls.certresolver: letsencrypt
    traefik.ingress.kubernetes.io/router.middlewares: nira-testnet-ratelimit@kubernetescrd
endpoints:
  - {name: rpc, host: rpc.testnet.example.org, role: rpc, port: evm}
  - {name: ws, host: ws.testnet.example.org, role: rpc, port: evm-ws}
```

Each endpoint becomes Service `<chain>-<name>` over the ready nodes of the role (more RPC nodes:
more capacity, a node down drops out) and an Ingress for its host, HTTPS only.

1. `deploy/https/traefik.yaml` (set the email and the edge server): k3s's own Traefik runs on
   the edge server, gets Let's Encrypt certificates and redirects http to https. It keeps the
   client's IP (`externalTrafficPolicy: Local`), so the rate limit is per client.
2. DNS: an A record per host to the edge server's public IP (ports 80 and 443 open there).
   One edge server: if it is down, the public endpoints are (the chain is not).
3. `deploy/https/ratelimit.yaml` in the chain's namespace: 20 requests/s per client IP, bursts
   of 50 (too many: 429).

Removing an endpoint from the Chain leaves its Service and Ingress: delete them by hand.

## Monitoring

`deploy/monitoring`: Prometheus and Grafana (kube-prometheus-stack; install steps in
`values.yaml`), what to scrape (`scrape.yaml`) and the Grafana dashboard **node-man: chain**
(`dashboard.yaml`):

- any chain, from the operator's `node_man_node_*` metrics: nodes running, alerts, held, waiting
  for a rollout restart, height per node, blocks behind the highest node, restarts;
- CometBFT chains, from the nodes' own metrics (port named `metrics`, any metric prefix): block
  time, transactions per second, missing validators, peers, rounds, voting power.

Grafana has an HTTPS host too (`grafana.example.org` in `values.yaml`). Alerts stay with
node-man's webhook; Alertmanager is off.

## Explorer

`chains/nira/explorer.yaml`: the Nira explorer (Blockscout fork) with Postgres and the contract
verifier, reading the archive node, on one host (`/api` and `/socket` to the backend, the rest to
the frontend). Steps at the top of the file.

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

Upgrading node-man: apply the new `deploy/operator.yaml` (image and `NODE_MAN_IMAGE`). The operator
restarts at once; the node pods follow through the rollout, one at a time, without stopping the
chain. Upgrading from a release before the rollout is safe too: the same update that brings the
new template switches the StatefulSets to `OnDelete`.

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
with a limited login (lists, node and chain pages, restart, maintenance stop and end). Then: two
node-man releases rolled out one pod at a time (validators last, at least 3 of 4 validators up,
blocks all the way); HTTPS endpoints (redirect, EVM, CometBFT and REST RPC, rate limit 429);
Prometheus and the Grafana dashboard; the explorer indexing the chain behind HTTPS.

## Next

1. ~~Faults and alerts~~ (done).
2. ~~Upgrades and snapshots; supervisor port secured~~ (done).
3. ~~Dashboard with node actions~~ (done; own dashboard, `node-man ui`).
4. ~~Explorer, HTTPS endpoints and monitoring~~ (done).
