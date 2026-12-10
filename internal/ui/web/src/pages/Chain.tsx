import { useState } from 'react';
import { api, mode, type Network, type Snapshot } from '../api';
import { Confirm, Copy, Dialog, Icon, Status, usePoll } from '../ui';
import { Faucet } from './Faucet';

// The chain tab: what other operators need to join (genesis, bootstrap peers, endpoints), the
// network's own domain and its DNS, and exports (genesis, keys, a node's data).

interface Info {
  chainId: string; image: string; domain: string; publicP2P: boolean; import: string[]; explorer?: string;
  genesis?: { sha256: string; time: string; size: number };
  peers: { Node: string; Role: string; Host: string; Peer: string; Via: string }[];
  endpoints: { name: string; port: string; url: string }[];
  stateSync?: { every: number; role: string; rpc?: string; firstAt?: number; config?: string };
  join: boolean;
  admin?: string; adminKept?: boolean;
}

export function Chain({ ns, net, onBootstrap }: { ns: string; net: Network; onBootstrap: () => void }) {
  const info = usePoll<Info>(`/api/networks/${ns}/info`, 10000);
  const snap = usePoll<Snapshot | null>(`/api/networks/${ns}/snapshot`, 60000).data;
  const i = info.data;
  if (info.error) return <p className="error">{info.error}</p>;
  if (!i) return <p className="muted">Loading…</p>;
  const peers = i.peers.filter((p) => p.Peer).map((p) => p.Peer).join(',');
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <section className="panel">
        <div className="phead"><h2>Joining this network</h2><span className="note grow">Give these to anyone running their own node</span>
          {i.join && <a className="btn" href={`/api/networks/${ns}/join`} download><Icon name="out" />Download join guide</a>}</div>
        <div className="pbody">
          <div className="facts">
            <span>Chain ID <b><code>{i.chainId}</code></b></span>
            <span>Software <b><code>{i.image}</code></b></span>
            {i.genesis && <span>Genesis time <b>{i.genesis.time}</b></span>}
          </div>
          {i.genesis
            ? <div className="row">
                <a className="btn" href={`/api/networks/${ns}/genesis`} download><Icon name="out" />Download genesis</a>
                <span className="note">SHA-256 <code>{i.genesis.sha256}</code></span>
              </div>
            : <p className="note">No genesis file stored for this network.</p>}
          {snap?.url && (
            <div className="row">
              <a className="btn" href={snap.url}><Icon name="out" />Download data snapshot</a>
              <span className="note">Height {/^[0-9]+$/.test(snap.height) ? Number(snap.height).toLocaleString() : snap.height}, {new Date(snap.time).toLocaleString()}, {(snap.size / 1e9).toFixed(1)} GB. SHA-256 <code>{snap.sha256}</code></span><Copy text={snap.url} />
            </div>)}
          {i.stateSync && <StateSync s={i.stateSync} />}
        </div>
      </section>

      {i.publicP2P && (
        <section className="panel">
          <div className="phead"><h2>Bootstrap nodes</h2>
            <button className="btn primary" onClick={onBootstrap}><Icon name="plus" />Add bootstrap node</button></div>
          <div className="pbody">
            <p className="muted">Nodes reachable from the internet, on their server's public IP or through a relay on another server. Other operators' nodes find the network through them: they go into their node's peer list.</p>
            {i.peers.length === 0
              ? <p className="note">None yet. Add one on a server with a public IP, or relay it through one; the port must be open in that server's firewall.</p>
              : <table>
                  <thead><tr><th>Node</th><th>Server</th><th>Address</th></tr></thead>
                  <tbody>{i.peers.map((p) => (
                    <tr key={p.Node}><td>{p.Node} <span className="muted">{p.Role}</span></td><td>{p.Host}{p.Via && <span className="muted"> via relay on {p.Via}</span>}</td>
                      <td>{p.Peer ? <code>{p.Peer}</code> : <span className="muted">starting…</span>}</td></tr>))}
                  </tbody>
                </table>}
            {peers && <div className="row"><code style={{ wordBreak: 'break-all' }}>{peers}</code><Copy text={peers} /></div>}
          </div>
        </section>
      )}

      {(i.endpoints.length > 0 || i.explorer) && (
        <section className="panel">
          <div className="phead"><h2>For wallets and apps</h2></div>
          <div className="pbody">
            <table><tbody>
              {i.endpoints.map((e) => <tr key={e.name}><td>{e.name}</td><td><code>{e.url}</code></td><td className="actions"><Copy text={e.url} /></td></tr>)}
              {i.explorer && <tr><td>explorer</td><td><a href={i.explorer} target="_blank" rel="noreferrer"><code>{i.explorer}</code></a></td><td /></tr>}
            </tbody></table>
          </div>
        </section>
      )}

      <Faucet ns={ns} domain={i.domain} />
      <p className="note">Domain and which services are public: the <a href={`#/n/${ns}/endpoints`}>Public endpoints</a> tab.</p>
      <Exports ns={ns} net={net} admin={i.admin} kept={i.adminKept} />
    </div>
  );
}

function Exports({ ns, net, admin, kept }: { ns: string; net: Network; admin?: string; kept?: boolean }) {
  const [keys, setKeys] = useState(false);
  const [adminKey, setAdminKey] = useState(false);
  const [snap, setSnap] = useState('');
  const [ask, setAsk] = useState(false);
  const sources = net.nodes.filter((n) => n.Role !== 'validator');
  return (
    <section className="panel">
      <div className="phead"><h2>Export</h2></div>
      <div className="pbody">
        <div className="row">
          <button className="btn" onClick={() => setKeys(true)}><Icon name="unlock" />Download private keys</button>
          <span className="note">Validator homes, operator and admin keys. Asks for your password and code again.</span>
        </div>
        {(admin || kept) && (
          <div className="row">
            {kept && <button className="btn" onClick={() => setAdminKey(true)}><Icon name="unlock" />Download admin wallet</button>}
            <span className="note">Admin wallet{admin && <> <code>{admin}</code></>}{kept
              ? ': its private key as a text file. To use it: your wallet, Import account, Private key, paste the file\'s content.'
              : ': yours, its key is not here.'}</span>{admin && <Copy text={admin} />}
          </div>)}
        <div className="row">
          <select value={snap} onChange={(e) => setSnap(e.target.value)} aria-label="Node to copy" style={{ width: "auto", minWidth: 220 }}>
            <option value="">Chain data of…</option>
            {sources.map((n) => <option key={n.Name} value={n.Name}>{n.Name} ({n.Role})</option>)}
          </select>
          <button className="btn" disabled={!snap} onClick={() => setAsk(true)}><Icon name="out" />Download chain data</button>
        </div>
        <p className="note">A copy of a node's data, to start a node fast anywhere. Validators' data is never exported: it holds their signing state.</p>
      </div>
      {keys && <KeyExport path={`/api/networks/${ns}/keys`} file={`${ns}-keys.tar.gz`} onClose={() => setKeys(false)} />}
      {adminKey && <KeyExport path={`/api/networks/${ns}/keys?only=network-keys/admin.key`} file={`${ns}-admin.key`} onClose={() => setAdminKey(false)} />}
      {ask && (
        <Confirm title={`Download ${snap}'s chain data`} action="Download" onClose={() => setAsk(false)}
          onDo={async () => { location.href = `/api/networks/${ns}/nodes/${snap}/snapshot`; }}>
          <p>{snap} stops while its data is copied, then starts again and catches up. This can take a while on a big chain; keep the page open until the download ends.</p>
        </Confirm>
      )}
    </section>
  );
}

export function KeyExport({ path, file, onClose }: { path: string; file: string; onClose: () => void }) {
  const [pw, setPw] = useState('');
  const [code, setCode] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const go = async () => {
    setBusy(true); setErr('');
    try { await api.download(path, { Password: pw, Code: code }, file); onClose(); }
    catch (e) { setErr((e as Error).message); setBusy(false); }
  };
  return (
    <Dialog title="Download private keys" onClose={onClose} footer={<>
      <button className="btn ghost" onClick={onClose}>Cancel</button>
      <button className="btn danger" disabled={busy || (!mode.noLogin && (!pw || code.length !== 6))} onClick={go}>Download keys</button>
    </>}>
      <p>Anyone with this file can sign as these validators and spend the admin and operator accounts. Store it encrypted and offline, e.g. <code>gpg -c {file}</code>, then delete the plain file.</p>
      <p className="note">Never start a copy of a validator while it runs here: two signers with one key get it slashed.</p>
      {!mode.noLogin && <div className="grid2">
        <label className="field">Password<input type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="current-password" /></label>
        <label className="field">Authenticator code<input inputMode="numeric" maxLength={6} value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" /></label>
      </div>}
      {err && <p className="error">{err}</p>}
    </Dialog>
  );
}

// StateSync: the [statesync] lines of an outsider's config.toml, to start from a recent state.
function StateSync({ s }: { s: NonNullable<Info['stateSync']> }) {
  if (s.firstAt) return <p className="note">State sync: the first snapshot comes at height {s.firstAt.toLocaleString()}.</p>;
  if (!s.config) return <p className="note">State sync: no running {s.role} node to read a trusted block from.</p>;
  const text = s.config;
  return (
    <div>
      <div className="row"><b>State sync</b><span className="note">In their node's <code>config/config.toml</code>: it starts from a recent state in minutes instead of syncing every block. Add the bootstrap nodes as peers too.</span><Copy text={text} /></div>
      <pre className="log">{text}</pre>
      {!s.rpc && <p className="note">Publish the network's CometBFT RPC first (Public endpoints tab).</p>}
    </div>
  );
}
