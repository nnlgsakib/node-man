# node-man guide

From empty servers to running networks: set up the first server and the dashboard, add more
servers, create networks (devnet, testnet, mainnet), and run their nodes, explorer and public
endpoints. Every step was rehearsed; the commands are the ones that worked.

Contents

1. [What node-man is](#1-what-node-man-is)
2. [What you need](#2-what-you-need)
3. [The first server](#3-the-first-server)
4. [The dashboard](#4-the-dashboard)
5. [Adding servers](#5-adding-servers)
6. [Networks](#6-networks)
7. [Nodes](#7-nodes)
8. [Public endpoints (RPC)](#8-public-endpoints-rpc)
9. [Explorer](#9-explorer)
10. [Upgrading the chain software](#10-upgrading-the-chain-software)
11. [Alerts and monitoring](#11-alerts-and-monitoring)
12. [Upgrading node-man](#12-upgrading-node-man)
13. [Security](#13-security)
14. [Troubleshooting](#14-troubleshooting)
15. [Command reference](#15-command-reference)
16. [Removing everything](#16-removing-everything)

---

## 1. What node-man is

node-man runs blockchain nodes on your own servers and keeps them healthy. You use it through a
web dashboard; underneath it is Kubernetes (k3s), which you do not need to know.

| Word | Meaning |
|---|---|
| **Server** | A machine (VPS or your own). All servers together form one **cluster**. |
| **First server** | The server that runs the cluster's control plane, node-man and the dashboard. Every other server joins it. |
| **Edge server** | The server that receives HTTPS traffic (dashboard, RPC, explorer) and gets the certificates. Usually the first server. |
| **Network** | One chain: devnet, testnet or mainnet. Its own genesis, keys, nodes, explorer. Several networks can share the same servers. |
| **Node** | One running copy of the chain software (`nirad`), with a role, on one server. It stays on that server with its data. |
| **Role** | `validator` (signs blocks), `rpc` (serves wallets and apps), `archive` (keeps all history; the explorer reads it), `full`, `seed`. |
| **Operator** | node-man's background service: starts nodes, peers them, watches them, restarts the stuck ones, rolls out upgrades one node at a time, sends alerts. |

What it does for you:

- creates a network's genesis and validator keys **inside the cluster** (they never travel over
  the internet or sit on a laptop);
- spreads nodes over servers, peers them, restarts what gets stuck, holds what must not restart
  (a validator that detects a copy of its own key stops and waits for you);
- upgrades nodes one at a time so the chain never stops;
- puts RPC endpoints and the explorer on HTTPS with Let's Encrypt and a rate limit;
- shows servers' CPU, memory and disk, and sends alerts to Telegram or Discord.

---

## 2. What you need

**Servers.** Linux with systemd (Ubuntu 22.04 or 24.04 recommended), 64-bit, each with a public
IP. Root, or a user with sudo. Each node asks for 0.5 CPU and 1 GB of memory and a 50 GB disk
(archive: 500 GB); the cluster itself takes about 1 GB on the first server and 300 MB on others.

| Network | Layout | Servers |
|---|---|---|
| Testnet (recommended start) | 4 validators on 4 servers, 2 RPC, 1 archive + explorer | 4 servers of 4 CPU / 8 GB / 160 GB, archive server with 600 GB+ disk |
| Small test | 4 validators, 1 RPC, all on 1–2 servers | 1–2 servers of 4 CPU / 8 GB |

With 4 validators the chain keeps going with 1 of them down; spread validators over servers so
one server down takes at most one validator. In general n validators survive ⌊(n−1)/3⌋ down.

**A domain**, with DNS you can edit: names like `dashboard.example.org`, `rpc.testnet.example.org`,
`explorer.testnet.example.org`, all pointing (A records) at the edge server.

**An email address** for Let's Encrypt (expiry notices).

**An authenticator app** on your phone (Google Authenticator, Aegis, 1Password, ...).

**Ports.** Open these in each provider's firewall and on each server (ufw example in 3.1):

| Port | From | To | Why |
|---|---|---|---|
| 22/tcp | you, and the first server | every server | SSH; the dashboard logs in once when you add a server |
| 6443/tcp | every server (and you, for kubectl) | first server | cluster control plane; servers join here |
| 51820/udp | every server | every server | encrypted network between servers (WireGuard) |
| 10250/tcp | every server | every server | node agent: logs, resource usage |
| 80/tcp, 443/tcp | internet | edge server | HTTPS (80 for Let's Encrypt and the redirect) |
| 26656/tcp | internet | servers with public p2p | only if outside nodes should peer with yours (optional) |

---

## 3. The first server

Commands below run **on your PC**; `vps1` stands for your first server (`root@203.0.113.1`, say).
Replace `203.0.113.1` with its public IP everywhere.

### 3.1 Prepare it

```bash
ssh root@203.0.113.1
apt-get update && apt-get -y upgrade
apt-get install -y curl
# firewall (if you use ufw): SSH, HTTPS, and the cluster ports from your other servers
ufw allow 22/tcp
ufw allow 80,443/tcp
ufw allow from 10.42.0.0/16          # pods
ufw allow from 10.43.0.0/16          # services
for ip in 203.0.113.2 203.0.113.3 203.0.113.4; do        # your other servers' IPs
  ufw allow from $ip to any port 6443,10250 proto tcp
  ufw allow from $ip to any port 51820 proto udp
done
ufw enable
exit
```

Each server you add later needs the same rules for the others (ports 6443 only on the first
server). A provider firewall (Hetzner, AWS security groups, ...) needs them too.

### 3.2 Install the cluster

```bash
ssh root@203.0.113.1 'curl -sfL https://get.k3s.io | sh -s - server \
  --node-name vps1 \
  --node-external-ip 203.0.113.1 \
  --tls-san 203.0.113.1 \
  --flannel-backend wireguard-native \
  --flannel-external-ip'
```

| Flag | Why |
|---|---|
| `--node-name vps1` | the server's name in the dashboard |
| `--node-external-ip`, `--tls-san` | the public IP: other servers join and reach it there |
| `--flannel-backend wireguard-native`, `--flannel-external-ip` | traffic between servers goes encrypted over their public IPs (works across providers and behind NAT) |

Check (about a minute):

```bash
ssh root@203.0.113.1 kubectl get nodes
# NAME   STATUS   ROLES           AGE   VERSION
# vps1   Ready    control-plane   40s   v1.37.3+k3s1
```

From here, `ssh root@203.0.113.1 kubectl ...` runs kubectl on the cluster. To run it on your PC
instead: copy `/etc/rancher/k3s/k3s.yaml` from the server to `~/.kube/config` and replace
`127.0.0.1` in it with the public IP. That file is full admin access: keep it private.

### 3.3 HTTPS (Let's Encrypt)

The first server becomes the edge server. In `deploy/https/traefik.yaml` set your email and the
edge server's name (`nodeSelector: {kubernetes.io/hostname: vps1}`), then:

```bash
ssh root@203.0.113.1 kubectl label node vps1 svccontroller.k3s.cattle.io/enablelb=true
ssh root@203.0.113.1 kubectl apply -f - < deploy/https/traefik.yaml
```

The label keeps ports 80 and 443 on the edge server only (other servers' ports stay free).

### 3.4 Install node-man

Download the release bundle (CRDs, operator, dashboard; images pinned to the release):

```bash
gh release download v0.3.0 -R nnlgsakib/node-man -p node-man.yaml
ssh root@203.0.113.1 kubectl apply -f - < node-man.yaml
ssh root@203.0.113.1 kubectl -n node-man get pods
# node-man-...      1/1 Running     (the operator)
# node-man-ui-...   1/1 Running     (the dashboard)
```

---

## 4. The dashboard

### 4.1 Put it on your domain

1. DNS: an A record `dashboard.example.org` → the edge server's public IP. Check with
   `nslookup dashboard.example.org` until it answers that IP.
2. In `deploy/ui-ingress.yaml` replace `dashboard.example.org` (twice) with yours, then:

```bash
ssh root@203.0.113.1 kubectl apply -f - < deploy/ui-ingress.yaml
```

The certificate comes within a minute of the first visit. Open `https://dashboard.example.org`.

To change the address later: **Settings → Dashboard address** (new A record first).

### 4.2 Create your account

1. Get the one-time setup token:
   ```bash
   ssh root@203.0.113.1 'kubectl -n node-man logs deploy/node-man-ui | grep "setup token"'
   ```
2. In the dashboard enter the token and a password (12 characters or more, twice).
3. Scan the QR code with your authenticator app, enter the 6-digit code it shows.

From now on you log in with the password plus the current code. Sessions last 12 hours; 5 wrong
logins from one address lock that address out for 10 minutes. There is one account: yours.

### 4.3 Let servers join

**Settings → Joining new servers**:

| Field | Value |
|---|---|
| Cluster address | `https://203.0.113.1:6443` |
| Join token | the output of `ssh root@203.0.113.1 cat /var/lib/rancher/k3s/server/node-token` |

Save. The token stays in the cluster; the dashboard never shows it again.

### 4.4 Tour

| Page | What is there |
|---|---|
| **Overview** | every server as a row with its nodes lit by state (green running, amber catching up, red down, violet stopped); CPU, memory, disk; a card per network with its height |
| **Servers** | add, inspect (usage over the last hour, its nodes), stop new nodes on one, remove |
| **Network** (left menu) | tabs Nodes, Chain (joining, domain, exports), Explorer, Public endpoints, Software, Events, Manage |
| **New network** (+ in the menu) | create a network |
| **Settings** | dashboard address, joining new servers, your password |

---

## 5. Adding servers

### 5.1 Prepare the new server

A fresh VPS: open the ports of section 2 (3.1 shows ufw), and make sure the first server can
reach its SSH port. Nothing else: the dashboard installs what it needs.

### 5.2 Add it

**Servers → Add server**:

| Field | Value |
|---|---|
| Name | its name in the cluster: lowercase letters, digits, dashes (`vps2`) |
| IP address or host | where the first server reaches it over SSH |
| SSH user, port | `root` and `22`, or a sudo user |
| Password, or SSH key | used for this once and **not stored**. A non-root user needs sudo; the same password is used for it |
| Public IP (optional) | only if the address above is not its public IP (a private network address, say) |

**Connect and install**. The log shows each step live: the SSH login (with the server's host key
fingerprint), the k3s agent download and install, then `waiting for vps2 to join`,
`vps2 is ready`, `done` (1–3 minutes). The server then appears in Overview and Servers.

What happened on the server: k3s's agent was installed as the systemd service `k3s-agent`,
joined with the join token, using its public IP for the encrypted network. To undo it there:
`/usr/local/bin/k3s-agent-uninstall.sh`.

### 5.3 Manage servers

| Do | Where |
|---|---|
| see its usage, nodes, pods | Servers → the server |
| stop new nodes landing on it (maintenance, before removal) | server page → **Stop new nodes here** (undo: **Allow new nodes**) |
| remove it from the cluster | server page → **Remove** (type its name). Refused while a node is placed on it: move or delete those first. Its other workloads move elsewhere. The first server cannot be removed |

A server that goes offline shows **Not ready**; its nodes show **down: node unreachable** and
come back by themselves when it does.

---

## 6. Networks

### 6.1 Create one

**+ New network**:

| Field | Value |
|---|---|
| Profile | `devnet` (fast blocks, short epochs), `testnet` (production settings), `mainnet` |
| Name | also its namespace: `testnet`, `mainnet`, ... |
| Chain ID | filled from the profile (`nira_9988992-1` for testnet); the number is the EVM chain ID wallets see. **Mainnet: enter your own** |
| Admin address (optional) | your admin wallet `0x...`; empty: a new admin key is made and kept in the cluster |
| Genesis validators | one row per validator, with its server. Spread them: one per server |
| Other nodes | RPC and archive nodes (and full, seed), each with its server |

**Create network**. The log shows each step: the namespace; the generator making the genesis and
the validator keys (in the cluster: its output goes straight into Secrets); the chain; each node.
Then **Open testnet**: nodes start within a minute and the height starts climbing.

### 6.2 Back up the keys (do this now)

The network's keys exist only in the cluster. Save a copy offline, encrypted:

```bash
ssh root@203.0.113.1 'kubectl -n testnet get secret network-keys val0-keys val1-keys val2-keys val3-keys -o yaml' > testnet-keys.yaml
gpg -c testnet-keys.yaml && shred -u testnet-keys.yaml       # keeps testnet-keys.yaml.gpg
```

| Secret | Holds |
|---|---|
| `network-keys` | `admin.key` (when no admin address was given) and every validator's `operator.key` |
| `val<i>-keys` | validator i's node home (`home.tgz`): consensus key and node key |

The dashboard always makes new keys for a new network; this backup is what you need to rebuild these
validators by hand on another cluster (README, Nodes: a Node with `keys: val0-keys`).

Or in the dashboard: network → **Chain → Export → Download private keys** (section 6.3).

### 6.3 Let others join (Chain tab)

Network → **Chain** holds what outside operators need to run their own node of the network:

| Part | What it is |
|---|---|
| **Joining this network** | chain ID, node software, **Download genesis** and its SHA-256 (they check it with `sha256sum genesis.json`) |
| **Bootstrap nodes** | nodes open to the internet; their addresses (`id@ip:26656`), and a **Copy** of the list for the outsiders' `persistent_peers` |
| **For wallets and apps** | the public RPC addresses and the explorer |
| **Domain** | the network's own name (below) |
| **Export** | private keys, and a copy of a node's chain data |

**Bootstrap nodes.** **Add bootstrap node** makes a `seed` node with p2p (port 26656) open on its
server's public IP, and tells the node that address. One per server. Open TCP 26656 in that
server's firewall. Two or three, on different servers, is good. Give outsiders the copied list.

**Domain.** Type a name you own (`testnet.example.org`) and **Use this domain**: the network gets
`rpc.`, `ws.`, `comet.` and `api.` under it (HTTPS, rate limited), and the explorer moves to
`explorer.`. The table under it shows each name's DNS: make an A record for each (or one wildcard
`*.testnet.example.org`) pointing at the edge server's IP shown there, then **Check again** until
all say Ready. Changing the domain later moves everything; the old names stop.

**Export.**
- **Download private keys**: asks your password and a code again, then saves
  `<network>-keys.tar.gz` (validator homes, operator and admin keys). Encrypt it
  (`gpg -c`) and delete the plain file. Every export is in the dashboard's log.
- **Download chain data**: a `.tar.gz` of an RPC, full or archive node's data, to start a node
  fast anywhere (unpack it into that node's home). The node stops while it is copied, then catches
  up. Validators' data is never exported.

### 6.4 Delete one

Network → **Manage → Delete network**, type its name. Every node, key and block of it is deleted
(back up the keys first if you may want them).

---

## 7. Nodes

Network → **Nodes**: every node with its role, server, state, height, peers, validator status and
alerts. The icons on each row:

| Icon | Action |
|---|---|
| Logs (lines) | live output of the node; untick **Follow** to stop scrolling |
| Restart (circle arrow) | the node software stops and starts (seconds). A validator misses those blocks |
| Stop for maintenance (pause) | stays stopped until you start it again (play). Server and data stay. Too many validators stopped at once halts the chain |
| Release (open lock) | shown only when a node stopped itself for safety (see below) |
| Delete (bin) | removes the node; tick **Also delete its chain data** to free its disk. Keys are kept |

**Add node** (top right): role, name, server, disk size, and **Start from**: sync from block 1,
or a copy of another node's data (much faster; that node pauses for the copy). Also:

- **Bootstrap node**: opens p2p on the server's public IP for outside nodes (section 6.3).
- **Import keys of an existing node**: upload its `priv_validator_key.json` (and `node_key.json`,
  `priv_validator_state.json`) to move a validator here, e.g. from a machine you ran by hand. The
  role becomes validator. **Stop the old one first and never start it again**: two copies of one
  validator double-sign and get slashed. With its `priv_validator_state.json` the node also
  refuses to re-sign heights the old one signed.

Brand-new validators register on-chain with the chain's own tools, then import their key here.

### States

| State | Meaning |
|---|---|
| Running | in sync and making progress |
| Catching up | syncing; normal after a start |
| Starting, Pending | being created or started (Pending for minutes: see Troubleshooting) |
| Held: maintenance | you stopped it |
| Held: exit code 3 | **safety stop**: the validator saw another node signing with its key |
| down: node unreachable | its server or pod is gone |
| stuck: height not moving | behind the others and not moving; RPC, full and archive nodes are restarted automatically, validators only alert |
| waiting to restart | a new version is queued; the rollout restarts it when its turn comes |

### The safety stop

A validator stops itself with exit code 3 when it sees its own key signing elsewhere: two copies
of one validator would double-sign and get slashed. **Find and stop the other copy first** (an
old server, a restored backup), then press **Release**. Never release while the other copy runs.

---

## 8. Public endpoints (RPC)

Network → **Public endpoints**. One row per public address:

| Column | Value |
|---|---|
| Name | short id (`rpc`, `ws`) |
| Address | `rpc.testnet.example.org` |
| Served by | the role whose nodes answer (`rpc`); every running node of that role shares the load |
| Port | EVM JSON-RPC, EVM WebSocket, CometBFT RPC, REST API |

Tick **HTTPS certificates from Let's Encrypt** (needs the DNS name to point at the edge server)
and **Rate limit** (20 requests a second per client, bursts of 50; over it: HTTP 429). **Save**.

DNS: an A record for each address → the edge server's IP. Test:

```bash
curl -s https://rpc.testnet.example.org -H 'content-type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}'
```

A typical set: `rpc.` (EVM JSON-RPC), `ws.` (EVM WebSocket), `comet.` (CometBFT RPC), `api.`
(REST). The **Chain** tab's **Domain** makes exactly this set in one step (section 6.3). More
RPC nodes = more capacity; a node that goes down drops out of the rotation.

---

## 9. Explorer

Needs an **archive** node in the network (Nodes → Add node, role archive).

Network → **Explorer**:

| Field | Value |
|---|---|
| Address | `explorer.testnet.example.org` (A record → edge server). Its own name, never the dashboard's: the explorer would hide the dashboard |
| Server | where its database and services run; best the archive node's server (it needs ~2 GB of memory) |
| Title | shown in the explorer |
| Version | nira-explorer release, `0.1.0` |
| HTTPS port | empty (443) |
| Certificate | Let's Encrypt |
| Mark it as a test network | for devnet and testnet |

**Deploy explorer**. Its panel then shows blocks indexed, transactions, and indexing progress,
with **Open**, **Restart**, **Pause** / **Resume** (stops every part of it and takes its address
offline; its database and settings stay, saving settings keeps it paused, and Resume carries on
indexing where it stopped), and **Remove** (optionally with its database; indexing starts over).

---

## 10. Upgrading the chain software

Network → **Software**.

**New release that keeps consensus** (a patch): set **Image** to the new version
(`ghcr.io/nnlgsakib/nirad:0.1.1`) → **Roll out**. Nodes restart one at a time: RPC and archive
first, validators last, each only while all others are healthy, at least a minute apart. With 4
validators at most one is ever down; blocks keep coming. A node that is down pauses the rollout:
fix it, or stop it for maintenance to let the rollout go on.

**Release that changes consensus** (a chain upgrade at a height): after the on-chain upgrade
proposal passes for height H, add under **Upgrades at a block height**: name, new image, and
**Switch at height H − 1** (the last block the old version makes). Every node switches at that
height by itself.

---

## 11. Alerts and monitoring

### Alerts to Telegram or Discord

Each alert is sent when it starts and when it ends: a node down, stuck, safety-stopped, a
validator jailed, a disk over 85 %, the whole chain stalled.

```bash
# Telegram (bot token from @BotFather; chat id of your group)
ssh root@203.0.113.1 "kubectl -n node-man create secret generic node-man-alerts \
  --from-literal=NODE_MAN_ALERT_URL=https://api.telegram.org/bot<token>/sendMessage \
  --from-literal=NODE_MAN_ALERT_BODY='{\"chat_id\":\"<chat id>\",\"text\":{{json .Text}}}'"
# or Discord (channel → Integrations → Webhooks)
ssh root@203.0.113.1 "kubectl -n node-man create secret generic node-man-alerts \
  --from-literal=NODE_MAN_ALERT_URL=https://discord.com/api/webhooks/<id>/<token> \
  --from-literal=NODE_MAN_ALERT_BODY='{\"content\":{{json .Text}}}'"
ssh root@203.0.113.1 kubectl -n node-man rollout restart deploy/node-man
```

### Grafana (optional)

`deploy/monitoring`: Prometheus and Grafana with the **node-man: chain** dashboard (nodes, height,
blocks behind, restarts; block time, transactions per second, missing validators, peers). Steps
at the top of `deploy/monitoring/values.yaml`. The dashboard's own server pages already show
CPU, memory and disk.

---

## 12. Upgrading node-man

```bash
gh release download v0.3.0 -R nnlgsakib/node-man -p node-man.yaml --clobber
ssh root@203.0.113.1 kubectl apply -f - < node-man.yaml
```

The operator and dashboard restart at once (you log in again). Node pods follow through the
rollout, one at a time, without stopping the chain.

---

## 13. Security

- **The dashboard can do everything** (it runs as cluster administrator). Keep it on HTTPS, use a
  strong password, keep the authenticator on your phone. Sessions are HttpOnly, Secure cookies.
- **SSH passwords and keys** you type in Add server are used once and never stored.
- **Validator and admin keys** are Kubernetes Secrets in the network's namespace. Back them up
  (6.2). The operator itself cannot read them.
- **The cluster's admin file** (`/etc/rancher/k3s/k3s.yaml`) and the **join token** are as powerful
  as the dashboard: never share them.
- **Firewall** as in section 2; port 6443 only from your servers and you.
- **Lost your authenticator**:
  ```bash
  ssh root@203.0.113.1 kubectl -n node-man patch secret node-man-ui --type json \
    -p '[{"op":"remove","path":"/data/password"},{"op":"remove","path":"/data/totp"}]'
  ssh root@203.0.113.1 kubectl -n node-man rollout restart deploy/node-man-ui
  ```
  then set the account up again with the new setup token (4.2).

---

## 14. Troubleshooting

| You see | Cause | Fix |
|---|---|---|
| Add server: `ssh: handshake failed` / `unable to authenticate` | wrong user or password, or root login disabled | check with `ssh user@ip` yourself; use a sudo user, or an SSH key |
| Add server: hangs at `waiting for vps2 to join`, then fails | the new server cannot reach the first server on 6443, or WireGuard 51820/udp is blocked | open the ports (section 2) in both the provider firewall and ufw; on the new server `curl -k https://203.0.113.1:6443/ping` must answer `pong` |
| Server **Not ready** | it is offline, or its agent stopped | on it: `systemctl status k3s-agent`, `journalctl -u k3s-agent -n 50` |
| Node **Pending** for minutes | its image cannot be pulled, or the server lacks memory or disk | `kubectl -n testnet describe pod val1-0` (bottom: Events). `ImagePullBackOff`: the image is private or the server has no internet; `Insufficient memory`: a bigger server, or move the node |
| Nodes on different servers have 0 peers | the encrypted network between servers is blocked | open 51820/udp between all servers; `kubectl get nodes -o wide` must show each server's public IP as EXTERNAL-IP |
| New network: `the generator cannot start: ...` | image error, shown with the reason | check the server's internet access; retry (the half-made network is removed) |
| HTTPS certificate not issued (browser warns) | DNS does not point at the edge server yet, or port 80 is closed | `nslookup <host>`; open 80/tcp; Traefik log: `kubectl -n kube-system logs deploy/traefik` |
| `held: exit code 3` | safety stop (double-sign guard) | section 7, The safety stop |
| `chain stalled` | a third or more of the voting power is down (2 of 4 validators) | bring validators back (Nodes tab); the chain resumes by itself |
| Locked out after wrong logins | 5 failures in 10 minutes | wait 10 minutes |
| Lost authenticator | | section 13 |

---

## 15. Command reference

All on the first server (`ssh root@203.0.113.1 ...`) or with the kubeconfig on your PC.

```bash
kubectl get nodes -o wide                         # servers
kubectl get chains.node-man.io -A                 # networks
kubectl -n testnet get nodes.node-man.io -o wide  # nodes: phase, height, peers, image, pending upgrade
kubectl -n testnet logs val0-0 -f                 # a node's log
kubectl -n testnet describe pod val0-0            # why a node does not start
kubectl -n testnet get events --sort-by=.lastTimestamp | tail
kubectl -n testnet patch node.node-man.io val0 --type merge -p '{"spec":{"hold":true}}'   # maintenance stop (false: start)
kubectl -n testnet annotate node.node-man.io val0 node-man.io/restart=now --overwrite      # restart
kubectl -n testnet annotate node.node-man.io val0 node-man.io/release=now --overwrite      # release a safety stop
kubectl -n node-man logs deploy/node-man          # operator log
kubectl -n node-man logs deploy/node-man-ui       # dashboard log
```

The `Chain` and `Node` fields (for editing YAML directly) are in the [README](../README.md).

---

## 16. Removing everything

1. Dashboard: delete each network (Manage tab).
2. Each added server: `/usr/local/bin/k3s-agent-uninstall.sh`.
3. The first server: `/usr/local/bin/k3s-uninstall.sh`.

Back up the keys (6.2) of any network you may want again before step 1.
