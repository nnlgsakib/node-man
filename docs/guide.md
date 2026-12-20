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

### Quick install (one script)

On the server itself, as root (its provider's web console will do: nothing runs on your PC):

```bash
curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/install.sh | bash
```

Or from your PC: the release has `install.sh`, `install.ps1` and `node-man.yaml`; download them into
one folder, then run **one** of:

```bash
bash install.sh --ssh root@203.0.113.1         # from Linux or macOS: copies itself to the server, runs there
```
```powershell
powershell -ExecutionPolicy Bypass -File install.ps1 root@203.0.113.1   # from Windows (built-in OpenSSH)
```

It checks the server (root, systemd, amd64/arm64, memory, disk, ports 80/443/6443 free, WireGuard),
installs what is missing (curl), then asks:

1. the server's public IP and name (lowercase, digits, dashes: `NIRA Panel` becomes `nira-panel`), and an
   optional extra name for the control plane;
2. whether to copy the cluster backups to S3 or Cloudflare R2 (the secret is read hidden, kept in a root-only file);
3. on ufw: whether to open SSH, HTTP/HTTPS and the cluster's own traffic;
4. how to reach the dashboard:
   - **my domain**: HTTPS with Let's Encrypt (an A record to the server first; it checks DNS);
   - **the server's IP**: HTTPS with a self-signed certificate (the browser warns once);
   - **nothing public**: it prints an SSH tunnel command for your PC. Cloudflare Tunnel: set it later in
     **Settings → Public access**.

It installs k3s with the settings of section 3.2 (encrypted Secrets, WireGuard between servers,
etcd snapshots), applies `node-man.yaml`, and ends with the dashboard's address and its one-time
setup token (section 4.2). The proxy is k3s's own Traefik: no nginx or other web server is needed.
Without a terminal, answers can be piped in: `printf '\n\n\nn\n2\n' | bash install.sh` (defaults, no
backups, the server's IP).

Then continue at section 4.2. The sections below do the same by hand. To start over:
`uninstall.sh` (section 16).

### By hand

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

First make a Cloudflare R2 bucket (dashboard → R2 → Create bucket, e.g. `nira-backups`) and an
API token for it (R2 → Manage API tokens → Object Read & Write, that bucket). Note the account
ID, the access key ID and the secret.

The server's settings go in a file, so the R2 secret is not on a command line:

```bash
ssh root@203.0.113.1 'mkdir -p /etc/rancher/k3s && umask 077 && cat > /etc/rancher/k3s/config.yaml' <<'EOF'
node-name: vps1
node-external-ip: 203.0.113.1
tls-san: [203.0.113.1, cp.example.org]
flannel-backend: wireguard-native
flannel-external-ip: true
cluster-init: true
secrets-encryption: true
etcd-snapshot-schedule-cron: "0 */6 * * *"
etcd-snapshot-retention: 28
etcd-s3: true
etcd-s3-endpoint: <account id>.r2.cloudflarestorage.com
etcd-s3-region: auto
etcd-s3-bucket: nira-backups
etcd-s3-folder: etcd
etcd-s3-access-key: <access key id>
etcd-s3-secret-key: <secret>
EOF
ssh root@203.0.113.1 'curl -sfL https://get.k3s.io | sh -s - server'
```

| Setting | Why |
|---|---|
| `node-name` | the server's name in the dashboard |
| `node-external-ip`, `tls-san` | the public IP: other servers join and reach it there. `cp.example.org` (an A record to it) lets you move the control plane to a new IP later |
| `flannel-backend: wireguard-native`, `flannel-external-ip` | traffic between servers goes encrypted over their public IPs (works across providers and behind NAT) |
| `cluster-init` | the cluster's state in etcd, which can be snapshotted and restored |
| `secrets-encryption` | Secrets (all keys) encrypted on disk |
| `etcd-snapshot-*`, `etcd-s3*` | a snapshot every 6 hours, 28 kept (a week), each copied to R2 |

**Save the server token now**, with the R2 details, in your password manager: a backup cannot be
restored without it.

```bash
ssh root@203.0.113.1 cat /var/lib/rancher/k3s/server/token
```

Check (about a minute):

```bash
ssh root@203.0.113.1 kubectl get nodes
# NAME   STATUS   ROLES                       AGE   VERSION
# vps1   Ready    control-plane,etcd,master   40s   v1.37.3+k3s1
ssh root@203.0.113.1 k3s etcd-snapshot save   # a first backup now; then: k3s etcd-snapshot ls
```

From here, `ssh root@203.0.113.1 kubectl ...` runs kubectl on the cluster. To run it on your PC
instead: copy `/etc/rancher/k3s/k3s.yaml` from the server to `~/.kube/config` and replace
`127.0.0.1` in it with the public IP. That file is full admin access: keep it private.

**A cluster installed before (without these settings):** add the `cluster-init`, `etcd-*` and
`secrets-encryption` lines to its `/etc/rancher/k3s/config.yaml`, then

```bash
systemctl restart k3s                  # moves the cluster's state into etcd
k3s secrets-encrypt status             # Encryption Status: Enabled
k3s secrets-encrypt rotate-keys          # re-encrypts the Secrets already stored
k3s etcd-snapshot save
```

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
gh release download v0.5.11 -R nnlgsakib/node-man -p node-man.yaml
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

From now on you log in with the password plus the current code, and stay logged in on that
browser for 30 days. Each code works once; if the answer is "used already", wait for the next.
The answer says what was wrong: the password, the code, or the clocks (your phone and the server
more than a minute apart: it says by how much). 5 wrong tries from one address lock that address
for 10 minutes, and the answer says how long is left. Key downloads and removals ask for the
password and a code again, except within 10 minutes of the last time you gave them. There is one
account: yours.

On a throwaway test cluster you can turn login off: env `NODE_MAN_UI_NO_LOGIN=1` on the
dashboard (`kubectl -n node-man set env deploy/node-man-ui NODE_MAN_UI_NO_LOGIN=1`). No password,
no code, key exports without re-check, and a red strip on every page. Never on a cluster reachable
from the internet: anyone who opens the page controls every network and can take every key.

### 4.3 Let servers join

Nothing to do: the first time you add a server, node-man finds how servers join on the control
plane (its IP, port 6443, and its k3s join token, read on it) and keeps them in **Settings →
Joining new servers**. The token stays in the cluster; the dashboard never shows it.

Set them there by hand only when new servers must reach the control plane at another address
(a private network or a load balancer):

| Field | Value |
|---|---|
| Cluster address | `https://203.0.113.1:6443` |
| Join token | the output of `ssh root@203.0.113.1 cat /var/lib/rancher/k3s/server/node-token` |

### 4.4 Tour

| Page | What is there |
|---|---|
| **Overview** | every server as a row with its nodes lit by state (green running, amber catching up, red down, violet stopped); CPU, memory, disk; a card per network with its height |
| **Servers** | add, inspect (usage over the last hour, its nodes), stop new nodes on one, remove |
| **Resources** | what each node, explorer part, faucet and system part uses: CPU, memory, disk, network |
| **Network** (left menu) | tabs Nodes, Chain (joining, domain, exports), Explorer, Resources, Public endpoints, Software, Events, Manage |
| **New network** (+ in the menu) | create a network |
| **Settings** | dashboard address, joining new servers, your password |

---

## 5. Adding servers

### 5.1 Prepare the new server

A fresh VPS: open the ports of section 2 in the provider's firewall, and make sure the first
server can reach its SSH port. Nothing else: the dashboard installs what it needs, turns on time
sync, and (ticked by default) sets up ufw on it.

### 5.2 Add it

**Servers → Add server**:

| Field | Value |
|---|---|
| Name | its name in the cluster: lowercase letters, digits, dashes (`vps2`) |
| IP address or host | where the first server reaches it over SSH |
| SSH user, port | `root` and `22`, or a sudo user |
| Password, or SSH key | used for this once and **not stored**. A non-root user needs sudo; the same password is used for it |
| Public IP (optional) | only if the address above is not its public IP (a private network address, say) |
| Set up its firewall | ufw lets in only SSH, HTTPS, chain p2p (26656), WireGuard (51820/udp), the kubelet from the control plane, and cluster traffic. Untick on a machine with other services and its own firewall |

**Connect and install**. The log shows each step live: the SSH login (with the server's host key
fingerprint), the k3s agent download and install, then `waiting for vps2 to join`,
`vps2 is ready`, `done` (1–3 minutes). The server then appears in Overview and Servers.

What happened on the server: k3s's agent (the control plane's version) was installed as the systemd service `k3s-agent`,
joined with the join token, using its public IP for the encrypted network. Time sync (timedatectl or
chrony) is on: block times need correct clocks; a clock off by more than 2 s is alerted. To undo it there:
`/usr/local/bin/k3s-agent-uninstall.sh`.

### 5.3 Manage servers

| Do | Where |
|---|---|
| see its usage, nodes, pods | Servers → the server |
| stop new nodes landing on it (maintenance, before removal) | server page → **Stop new nodes here** (undo: **Allow new nodes**) |
| remove it from the cluster | server page → **Remove** (type its name). Refused while a node is placed on it: move or delete those first. Its other workloads move elsewhere. The first server cannot be removed |

**What uses a server.** **Resources** (left menu) shows every server as a bar, split by what runs
on it: chain nodes, the explorer's database, indexer, website and verifier, the faucet, node-man's
own parts, and the system (Linux, Kubernetes). The thin line above it is how full the server is.
Switch between CPU, memory, disk and network; the list below ranks everything by it, with the last
hour as a line. Point at a block or a line for the figures, click a block to open the node or
explorer. The same view is on each server's page, each network's **Resources** tab and, for one
node, on the node's page.

- Figures are measured every 30 seconds and kept for an hour, in the dashboard's memory: updating
  node-man starts them over. For longer history: Grafana (section 11).
- Memory is what cannot be freed at once, without the files Linux caches. CPU is in cores: `1.50 cores`
  is one and a half processors busy.
- Disk is the chain data of nodes, and the database of the explorer (measured every 10 minutes;
  "–" in its first minute).
- Network is each part's own traffic, also between parts on the same server.

A server that goes offline shows **Not ready**; its nodes show **down: node unreachable** and
come back by themselves when it does.

**Firewall.** Server page → **Firewall**: its public ports, open or closed, applied on the server
at once (a short privileged task on it) and kept over reboots (`node-man-firewall.service`):

| Toggle | Ports |
|---|---|
| Web | 80, 443: close on servers that are not the edge; behind Cloudflare Tunnel, the edge's 443 serves only the dashboard on the IP (Public access) |
| Chain p2p | 26656–26755: bootstrap nodes and relays on this server |
| SSH only from one address | 22 (or your port) from one IPv4 address or range; over IPv6 closed |

Closed ports are dropped before anything else on the server sees them (the raw table, on the
public interface), so ports Kubernetes forwards close too; ufw's rules would not. The cluster's own
ports (WireGuard 51820/udp, kubelet 10250, the API 6443, pod and service networks) are never
touched. A wrong SSH address locks you out of SSH only: open it again here.

---

## 6. Networks

### 6.1 Create one

**+ New network**:

| Field | Value |
|---|---|
| Profile | `devnet` (fast blocks, short epochs), `testnet` (production settings), `mainnet` |
| Name | also its namespace: `testnet`, `mainnet`, ... |
| Chain ID | filled from the profile (`nira_9988992-1` for testnet); the number is the EVM chain ID wallets see. **Mainnet: enter your own** |
| Admin wallet | gets the supply not reserved (Nira: about 70%, 357 million NIRA). **Create one**: node-man makes the key and keeps it in the cluster; download it after (Chain tab → Export → **Download admin wallet**, a text file with the private key: your wallet → Import account → Private key). **My wallet**: paste its address (or **From browser wallet**); its key never comes here. Mainnet: always your own wallet, a hardware one |
| Genesis validators | one row per validator, with its server. Spread them: one per server. With fewer servers (a single one, say), testnet and mainnet need **Create anyway** ticked: a server down then stops the chain; add servers and move validators later |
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

**Operator keys.** A genesis validator's operator key (its bond and rewards) is in `network-keys`
until you take it out: on the validator's page, **Operator key** downloads it (password and code),
import it into your own wallet (a hardware wallet for a mainnet), then **Remove operator key**
deletes node-man's copy. From then on rewards, unjail and exit are done from your wallet (the
explorer's My validator page).

The dashboard always makes new keys for a new network; this backup is what you need to rebuild these
validators by hand on another cluster (README, Nodes: a Node with `keys: val0-keys`).

Or in the dashboard: network → **Chain → Export → Download private keys** (section 6.3).

### 6.3 Let others join (Chain tab)

Network → **Chain** holds what outside operators need to run their own node of the network:

| Part | What it is |
|---|---|
| **Joining this network** | chain ID, node software, **Download genesis** and its SHA-256 (they check it with `sha256sum genesis.json`); the newest stored data snapshot (below); ready-made state sync settings; **Download join guide**: all of it as step-by-step Markdown (with storage set up, the genesis is put there for a download link) |
| **Bootstrap nodes** | nodes open to the internet; their addresses (`id@ip:26656`), and a **Copy** of the list for the outsiders' `persistent_peers` |
| **For wallets and apps** | the public RPC addresses and the explorer |
| **Faucet** | a page where anyone gets test coins (below) |
| **Export** | private keys, and a copy of a node's chain data |

**Bootstrap nodes.** **Add bootstrap node** makes a `full` node with p2p (port 26656) open on its
server's public IP, and tells the node that address. Outsiders' nodes sync blocks and state-sync
snapshots from it (a `seed` node would only hand out addresses, and the ones it knows are
private to the cluster). One per server on its own IP. A server without a public IP (home, behind NAT), or one that
already has one: **Reachable at → A relay on** a server with a public IP: a small relay there
takes the next free port from 26656 and forwards to the node (wherever it runs, moves included);
the address shown is that server's IP and port. Open the port in that server's firewall. Two or
three, on different servers, is good. Give outsiders the copied list.

**Domain** (Public endpoints tab → **Domain and publishing**). Type a name you own
(`testnet.example.org`), tick the services to publish, **Save changes**: they get `rpc.`, `ws.`,
`comet.`, `api.`, `explorer.`, `faucet.` under it (HTTPS, rate limited); unticked ones stay local.
The table under it shows each name's DNS: make an A record for each (or one wildcard
`*.testnet.example.org`) pointing at the edge server's IP shown there, until all say Ready.
Changing the domain later moves everything; the old names stop. Behind Cloudflare: section 8.1.

**Export.**
- **Download private keys**: asks your password and a code again, then saves
  `<network>-keys.tar.gz` (validator homes, operator and admin keys). Encrypt it
  (`gpg -c`) and delete the plain file. Every export is in the dashboard's log.
- **Download chain data**: a `.tar.gz` of an RPC, full or archive node's data, to start a node
  fast anywhere (unpack it into that node's home). The node stops while it is copied, then catches
  up. Validators' data is never exported.

**Snapshot storage** (Settings). A copy of the chain data goes off the servers every day (the
chain's `snapshot.every`), 3 kept, each with a SHA-256. New nodes can **Start from** the stored
snapshot (the checksum is checked), and the Chain tab links it for outsiders. Make a second R2
bucket for it (e.g. `nira-snapshots`, not the backups bucket: control-plane backups hold every
key and must stay private), turn on its public access (R2 → the bucket → Settings → Public access:
a custom domain, or the r2.dev URL), and an API token with Object Read & Write on it. In
Settings → **Snapshot storage**: endpoint `<account id>.r2.cloudflarestorage.com`, bucket, the
token's access key ID and secret, the public URL. **Save** checks the bucket with a test write.
The first snapshot comes within 10 minutes; its node stops while it streams, then catches up. A
failed snapshot is alerted.

**State sync.** RPC and full nodes keep app snapshots every 1000 blocks. The Chain tab shows the
`[statesync]` lines for an outsider's `config.toml` (needs a `comet.` endpoint): their node
starts from a recent state in minutes.

**Faucet.** **Set up faucet**: an address (`faucet.<domain>`, with a DNS A record to the edge
server), coins per request (1) and the wait between requests per address and per IP (a day). It
runs `nira-faucet` (a Nira page: the wallet's address in one click, the network added to the
wallet, each payout linked to the explorer). **Pays from**: a new key (node-man makes it; send coins
to the account it shows), **my funded key** (a private key holding coins, pasted), or **the admin
wallet** when node-man made and keeps it. The admin wallet puts the whole admin balance in a public
service: prefer a new key sent only what it should give out. Below 10 payouts left it shows red. For
a public testnet add an hCaptcha site key and secret (free at hcaptcha.com), or scripts drain it.
**Remove** keeps its key and coins.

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

Click a node's name for **its page**: state and probe fields, logs, restart, stop, move (when its
server is down), **Download
keys** (its key files, plus the operator key if node-man keeps one; asks for password and code),
**Download data** (not for validators), delete, and its **Settings (spec)** as YAML (saved, the
node restarts with them; chain, role and server stay) with the whole resource below.

**Add node** (top right) walks through four steps:

1. **Role**: validator, rpc, full, archive or seed, each with what it is for.
2. **Server**: each ready server with its load and public IP. For a validator, a server that
   would hold a third or more of the validators is flagged (the dashboard refuses it, except on
   devnets).
3. **Setup**: name and disk size, then what the role needs:
   - rpc, full, archive, seed: **Start from** (block 1, the stored snapshot, or a copy of another
     node's data); full and seed: **Bootstrap node** (p2p open on a public IP or through a relay,
     section 6.3); rpc: the addresses it serves.
   - validator, **New validator**: the node makes new keys, and you pick its **operator key**, the
     key that holds the bond (100,000 NIRA) and the rewards: **a new key** node-man makes, or **my
     key** pasted in (a funded one, say). It stays in Secret `<node>-operator` only until the
     validator is on the chain (see below): while it is there, whoever controls the cluster controls
     the bond. With **Register by itself** node-man sends the bond as soon as the node is synced and
     the key is funded.
   - validator, **Move a registered validator here**: upload its `priv_validator_key.json`,
     `node_key.json`, `duty_key.json` and `priv_validator_state.json` (e.g. from a machine you ran by
     hand). **Stop the old one first and never start it again**: two copies of one validator
     double-sign and get slashed. With its `priv_validator_state.json` the node refuses to re-sign
     heights the old one signed; without its `duty_key.json` it cannot vote on checkpoints and is jailed.
4. **Review**, then **Create node**: you land on the node's page.

### A new validator's setup

The node's page shows **Validator setup** (a validator not on the chain yet shows **setup not
finished** in the Nodes list):

1. **Node synced**: registering before it caught up gets it jailed.
2. **Operator key**: make a new one or paste yours, if not chosen when adding the node.
3. **Bond funded**: the balance against the bond plus fees; send the shortfall to the address shown.
4. **Register**: the node builds the register transaction (its keys sign a proof for this operator)
   and node-man checks it with the chain first; a refusal shows here (say, this key already runs a
   validator). **Send the bond now**, or tick **Send by itself** (checked every 30 s). After a
   failure it stops sending by itself until you tick it again.
5. **Active**: pending until the next epoch (about 1 hour), then active.
6. **Operator key to a cold wallet**: **Download keys** (the file has `operator.key`), import it
   into a cold or hardware wallet, then **Remove the key from the cluster** (password and code;
   node-man deletes its only copy). From then on manage the validator from that wallet in the
   explorer's **My validator** page: claim rewards, change the duty key, unjail, exit and withdraw.

The chain's steps come from its kind (`chains/nira/network.yaml`, `join:`): nothing about Nira is
built into node-man.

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

### Move a node to another server

To empty a server, use a bigger one or spread the load: the arrow icon in the Nodes list, or **Move
to another server** on the node's page. Both servers must be up. The node goes with everything it
has: chain data, keys, settings, and a validator's signing record.

1. **Copy the data**: the node keeps running. Files that changed meanwhile are copied again, until
   little is left.
2. **Stop it, copy the last changes**: the node stops, and every file is checked against the
   original. This and the next step are the only time it is away, usually under a minute.
3. **Switch to the copy**: name, address in the cluster and public endpoints stay the same. A
   bootstrap node with p2p open on its server gets a new public address: give others the new one
   (Chain tab).
4. **Start on the new server**. Once it runs there, the old copy is deleted.

- The node's page shows each step and how far it is. If something fails, it says why and tries
  again by itself; restarting the dashboard or a server only pauses it.
- **Stop the move** works during steps 1 and 2: the node stays where it was.
- A validator misses the blocks made while it is stopped. It cannot sign twice: it is fully stopped
  on the old server before it can start on the new one. If another validator is down and stopping
  this one would halt the chain, the move waits.
- The copy between servers is as private as your cluster network: encrypted with the settings of
  section 3 (`wireguard-native`).

### A server is down

Its nodes show **server down** (and you get an alert after 3 minutes). If it comes back, they
start again by themselves. If it is gone for good:

1. Delete it at the provider (power it off for good). For a validator this matters: if it still
   ran, cut off from the cluster, two copies would sign and the validator is slashed.
2. Each of its nodes: the arrow icon, **Move to another server**: pick a server and **Start
   from** a copy of another node's data. A validator asks you to type the dead server's name.
   Its data stayed on the dead disk; the node catches up from the copy, with its keys.
3. Servers → the dead server → **Remove**.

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
and **Rate limit** (20 requests a second per client, bursts of 50, and at most 20 open at once,
WebSockets included; over it: HTTP 429). **Save**.

Every public request goes through a filter on the node (the chain's `guards`): EVM calls `eth_`,
`net_` and `web3_` only (no `debug_`, `admin_`, `txpool_`), CometBFT without `unsafe_` and
`dial_`, at most 20 calls in a batch, bodies up to 1 MiB. Archive nodes never serve public
endpoints: they run debug APIs (an endpoint on them is refused).

DNS: an A record for each address → the edge server's IP. Test:

```bash
curl -s https://rpc.testnet.example.org -H 'content-type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}'
```

A typical set: `rpc.` (EVM JSON-RPC), `ws.` (EVM WebSocket), `comet.` (CometBFT RPC), `api.`
(REST). **Public endpoints → Domain and publishing** makes this set in one step: one domain per
network (in Cloudflare mode, picked from your Cloudflare domains), and a tick per service (JSON-RPC,
WebSocket, CometBFT, REST, explorer, faucet): ticked ones get their address, the rest stay local
(running, no public address). **Unpublish all** takes every address down. Below it, **Addresses
by hand** edits each address one by one. More
RPC nodes = more capacity; a node that goes down drops out of the rotation.

### 8.1 Public access: your domain, Cloudflare Tunnel or test names

**Settings → Public access** says how every public name (endpoints, explorers, faucets, the
dashboard address) reaches the cluster. Changing it makes them all again.

| Mode | How | Needs |
|---|---|---|
| **Your domain** (the default) | DNS A records → the edge server; HTTPS with Let's Encrypt | a public IP on the edge server, ports 80 and 443 open |
| **Cloudflare Tunnel** | `cloudflared` (two copies, on different servers) connects out to Cloudflare; Cloudflare serves HTTPS and forwards to the cluster | a domain on Cloudflare (free plan works); no public IP, no open port |
| **Test names** | plain HTTP on a port you choose; no certificates | nothing: `<network>.localhost` works on the machine itself, `<network>.<edge-ip>.sslip.io` on your LAN |

**Cloudflare Tunnel, step by step.**

1. dash.cloudflare.com → My Profile → API Tokens → Create Token → Custom token, with
   *Account · Cloudflare Tunnel · Edit*, *Zone · DNS · Edit*, *Zone · Zone · Read* (your domain).
2. **Settings → Public access → Cloudflare Tunnel**, paste it, **Connect**. node-man makes a
   tunnel named `node-man` (or reuses it).
3. **Use this**. node-man starts `cloudflared`, routes every public name to Traefik, makes a
   proxied CNAME for each name (`→ <tunnel>.cfargotunnel.com`; an A record it made earlier for
   the edge server is replaced), and hides Traefik from the servers' own ports (80/443 closed;
   only `cloudflared` reaches it). Every 2 minutes it checks again.
   The dashboard itself stays on the edge server's IP (`https://<IP>`, a self-made certificate: the
   browser warns) until you untick **Settings → Public access → Dashboard also on the
   server's IP**; only the dashboard answers there, the networks' names stay tunnel-only. To
   untick it, first set **Settings → Dashboard address** to a name under your Cloudflare domain
   (`dashboard.example.org`), or the dashboard would lose its way in.
4. Names stay one level under your Cloudflare domain, so the free certificate covers them:
   network domain `testnet.example.org` → `rpc-testnet.example.org`,
   `explorer-testnet.example.org`. A domain equal to the zone gives `rpc.example.org`.
5. Put the dashboard behind **Cloudflare Access** (Zero Trust → Access → Applications → Self-hosted,
   its address, a policy with your email). Free, and a second login in front of node-man's own.

Rate limits and the faucet see the real client: the rate limit counts per `Cf-Connecting-Ip`
(set by Cloudflare; it cannot be faked, Traefik is not reachable around the tunnel) and the faucet
skips two proxies. A name with a DNS record node-man did not make shows as a problem under
**Public access** (delete that record in Cloudflare). Back to **Your domain**: routes and the
CNAMEs node-man made are removed and Traefik takes ports 80/443 again; point the A records back at
the edge server. **Disconnect** (only outside Cloudflare mode) deletes the tunnel.

p2p (bootstrap nodes) is plain TCP and does not go through Cloudflare: see **Bootstrap nodes**
(section 6.3) for servers without a public IP.

**Test names.** For a lab: **Public access → Test names**, the port your edge answers on (80, or
the one Docker maps). **Domain and publishing** then offers `<network>.localhost` and
`<network>.<edge-ip>.sslip.io`; URLs everywhere carry `http://` and the port.

---

## 9. Explorer

Needs an **archive** node in the network (Nodes → Add node, role archive).

Network → **Explorer**:

| Field | Value |
|---|---|
| Address | `explorer.testnet.example.org` (A record → edge server). Its own name, never the dashboard's: the explorer would hide the dashboard |
| Server | where its database and services run; best the archive node's server (it needs ~2 GB of memory) |
| Title | shown in the explorer |
| Version | nira-explorer release, `0.1.3`; the newest is shown with **Use** (save to update: backend and frontend restart on it, the chain is untouched) |
| HTTPS port | empty (443) |
| Certificate | Let's Encrypt |
| Mark it as a test network | for devnet and testnet |

**Deploy explorer**. Its panel then shows blocks indexed, transactions, and indexing progress,
with **Open**, **Restart**, **Pause** / **Resume** (stops every part of it and takes its address
offline; its database and settings stay, saving settings keeps it paused, and Resume carries on
indexing where it stopped), and **Remove** (optionally with its database; indexing starts over).

**Images and environment (advanced)**, under the settings: a whole image name for the backend or
the frontend (another build or registry; empty takes the Version's), and environment variables,
`NAME=value` per line, added or replacing the built-in ones (`NAME=` removes a built-in one; quotes
around a value are dropped, as in a `.env` file; "runs with" lists what each part has now).
Variables from Secrets (database password) cannot be changed here, and values are stored in plain
text: no passwords or API secrets. Saving restarts the part that changed. Each part's status has
its own restart button; hover it for the image it runs.

---

## 10. Upgrading the chain software

Network → **Software**.

**New release that keeps consensus** (a patch): set **Image** to the new version
(`ghcr.io/nnlgsakib/nirad:0.2.1`) → **Roll out**. Nodes restart one at a time: RPC and archive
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
validator jailed, a disk over 85 %, a clock off by more than 2 s, the whole chain stalled, a
server down, the control-plane backup missing or older than 12 hours. A failed send is tried
again (3 times).

**Settings → Alerts**: the webhook, the message (buttons fill in Telegram, Discord, Slack), then
**Send a test alert**.
- Telegram: a bot from @BotFather; webhook `https://api.telegram.org/bot<token>/sendMessage`;
  put your group's chat id into the message.
- Discord: channel → Integrations → Webhooks → its URL.

**Heartbeat** (do this: it is the only alarm when the control plane itself dies). Make a free
account at healthchecks.io, a project, and copy its ping URL with a slug:
`https://hc-ping.com/<ping key>/{network}`. Each network gets its own check (create them with
period 1 minute, grace 3 minutes, or let auto-provisioning make them), pinged every minute while
it makes blocks. Connect the project to the same Telegram or Discord. The pings stop when the
control plane is down or the chain halts, and healthchecks.io alerts you.

### Grafana (optional)

`deploy/monitoring`: Prometheus and Grafana with the **node-man: chain** dashboard (nodes, height,
blocks behind, restarts; block time, transactions per second, missing validators, peers). Steps
at the top of `deploy/monitoring/values.yaml`. The dashboard's own server pages already show
CPU, memory and disk.

---

## 12. Upgrading node-man

On the first server, as root:

```bash
curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/update.sh | bash
bash update.sh v0.5.11          # or a given release (the script from that release)
```

It shows the running and the new version, applies the release's `node-man.yaml` and waits for the
operator and the dashboard; the dashboard is away for a few seconds. Chain nodes,
explorers and faucets keep running: an update restarts no node pod (it ends with the count, 0).
Their supervisor (node-man's part in each node pod) moves to the new version at the node's next
chain-software upgrade (section 10), which restarts it anyway. Settings, keys and the account stay:
they are in Secrets.

From a PC instead: `gh release download v0.5.11 -R nnlgsakib/node-man -p node-man.yaml --clobber`, then
`ssh root@203.0.113.1 kubectl apply -f - < node-man.yaml`. Before v0.5.3 an update restarted the node
pods, one at a time, without stopping the chain.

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

### Losing the control plane

The chain keeps going while the control plane is down, if no server holds a third of the
validators (the dashboard refuses such networks). Nodes already running stay up; no upgrades,
alerts or dashboard until it is back. Your heartbeat check (Settings → Alerts) tells you.

Restore on a new server (best with the same IP; else point `cp.example.org` at the new one):

```bash
# on the new server: the same /etc/rancher/k3s/config.yaml as the old one (section 3.2), then
curl -sfL https://get.k3s.io | INSTALL_K3S_SKIP_START=true sh -s - server
k3s etcd-snapshot ls                                  # lists the snapshots in R2
k3s server --cluster-reset --cluster-reset-restore-path=<snapshot name> --token=<saved token>
systemctl start k3s
```

Everything comes back: networks, nodes, keys, settings, your dashboard account. If the IP
changed and the other servers joined by IP, on each of them: set the new address in
`/etc/systemd/system/k3s-agent.service.env` (`K3S_URL`) and `systemctl restart k3s-agent`.
Nodes that ran on the old control-plane server: move them (section 7, A server is down).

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

Back up the keys (6.2) of any network you may want again first: nothing is recoverable after.

On each server, added ones first, the first server last (it holds the cluster):

```bash
curl -fsSL https://github.com/nnlgsakib/node-man/releases/latest/download/uninstall.sh | bash
```

It says what the server is (the control plane or an added server) and the networks in the
cluster, asks you to type `delete`, then removes k3s with every node, key and block on that
server, node-man, the dashboard and their settings (the NAT address unit included). Firewall
rules stay. The server is then fresh for `install.sh` again.

A failed install (k3s that does not start) needs no uninstall: `install.sh` finds it and offers to
remove it.
