# Join {{.Network}} ({{.ChainID}})

How to run your own node of this network. Linux, 8 cores, 32 GB RAM, NVMe disk for a validator;
less for a full node.

## 1. Install

The node software: `{{.Image}}` (Docker), or `nirad` built at the same version.

```bash
nirad init <your-node-name> --chain-id {{.ChainID}} --home ~/.nira
```

## 2. Genesis

```bash
{{- if .GenesisURL}}
curl -fL -o ~/.nira/config/genesis.json {{.GenesisURL}}
{{- else}}
# get genesis.json from the network team, into ~/.nira/config/
{{- end}}
echo "{{.GenesisSHA256}}  $HOME/.nira/config/genesis.json" | sha256sum -c
```

## 3. Settings

In `~/.nira/config/config.toml`:

```toml
[p2p]
persistent_peers = "{{.Peers}}"{{if not .Peers}}   # none yet: ask the network team for bootstrap peers{{end}}
[consensus]
timeout_commit = "{{.Vars.timeoutCommit}}"
```
{{- if .StateSync}}

## 4. Start from a recent state

State sync: your node fetches a recent state from the network in minutes, instead of every block
since genesis. Also in `config.toml`:

```toml
{{.StateSync}}
```
{{- end}}
{{- if .Snapshot}}

{{if .StateSync}}Or{{else}}## 4. Start from a snapshot

Faster than syncing every block:{{end}} unpack the data snapshot of height {{.Snapshot.Height}} ({{.Snapshot.Time.Format "2006-01-02"}}) into
the home:

```bash
curl -fL -o snap.tar.gz {{.Snapshot.URL}}
echo "{{.Snapshot.SHA256}}  snap.tar.gz" | sha256sum -c
tar -xzf snap.tar.gz -C ~/.nira && rm snap.tar.gz
```
{{- end}}

## 5. Run

```bash
nirad start --home ~/.nira
```

It is synced when `curl -s localhost:26657/status | jq .result.sync_info.catching_up` says
`false`.
{{- if or .Endpoints .Explorer .Faucet}}

## Public endpoints
{{range .Endpoints}}
- {{.Name}}: {{.URL}}
{{- end}}
{{- if .Explorer}}
- explorer: {{.Explorer}}
{{- end}}
{{- if .Faucet}}
- faucet (test coins): {{.Faucet}}
{{- end}}
{{- end}}

## Become a validator

Once synced: a wallet with the bond (100,000 NIRA plus gas), then

```bash
nirad duty address --home ~/.nira           # makes config/duty_key.json: back it up
nirad duty register-tx --operator 0xYourWallet --home ~/.nira
```

and send the printed transaction from that wallet (the explorer's **Consensus → Become a
validator**, or `cast send`). Back up `config/priv_validator_key.json` and `duty_key.json`, and
never run two nodes with the same keys: the network slashes double signing.
