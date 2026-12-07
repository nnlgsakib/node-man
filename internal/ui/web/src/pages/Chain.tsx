import { useState } from 'react';
import { api, type Network } from '../api';
import { Confirm, Dialog, Icon, Status, usePoll } from '../ui';

// The chain tab: what other operators need to join (genesis, bootstrap peers, endpoints), the
// network's own domain and its DNS, and exports (genesis, keys, a node's data).

interface Info {
  chainId: string; image: string; domain: string; publicP2P: boolean; import: string[]; explorer?: string;
  genesis?: { sha256: string; time: string; size: number };
  peers: { Node: string; Role: string; Host: string; Peer: string }[];
  endpoints: { name: string; port: string; url: string }[];
}
interface Dns { edge: string[]; records: { Host: string; Got: string[] | null; OK: boolean }[] }

function Copy({ text }: { text: string }) {
  const [done, setDone] = useState(false);
  return <button className="btn ghost" disabled={!text} onClick={() => navigator.clipboard.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1500); })}>
    {done ? 'Copied' : 'Copy'}</button>;
}

export function Chain({ ns, net, onBootstrap }: { ns: string; net: Network; onBootstrap: () => void }) {
  const info = usePoll<Info>(`/api/networks/${ns}/info`, 10000);
  const i = info.data;
  if (info.error) return <p className="error">{info.error}</p>;
  if (!i) return <p className="muted">Loading…</p>;
  const peers = i.peers.filter((p) => p.Peer).map((p) => p.Peer).join(',');
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <section className="panel">
        <div className="phead"><h2>Joining this network</h2><span className="note">Give these to anyone running their own node</span></div>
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
        </div>
      </section>

      {i.publicP2P && (
        <section className="panel">
          <div className="phead"><h2>Bootstrap nodes</h2>
            <button className="btn primary" onClick={onBootstrap}><Icon name="plus" />Add bootstrap node</button></div>
          <div className="pbody">
            <p className="muted">Nodes reachable from the internet on their server's public IP. Other operators' nodes find the network through them: they go into their node's peer list.</p>
            {i.peers.length === 0
              ? <p className="note">None yet. Add one on a server with a public IP; port 26656 must be open in its firewall.</p>
              : <table>
                  <thead><tr><th>Node</th><th>Server</th><th>Address</th></tr></thead>
                  <tbody>{i.peers.map((p) => (
                    <tr key={p.Node}><td>{p.Node} <span className="muted">{p.Role}</span></td><td>{p.Host}</td>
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

      <Domain ns={ns} info={i} reload={info.reload} />
      <Exports ns={ns} net={net} />
    </div>
  );
}

function Domain({ ns, info, reload }: { ns: string; info: Info; reload: () => void }) {
  const [d, setD] = useState(info.domain);
  const [le, setLe] = useState(true);
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const dns = usePoll<Dns>(info.domain ? `/api/networks/${ns}/dns` : null, 60000);
  const save = async () => {
    setBusy(true); setMsg('');
    try { await api.put(`/api/networks/${ns}/domain`, { Domain: d, LetsEncrypt: le }); setMsg('Saved'); reload(); dns.reload(); }
    catch (e) { setMsg((e as Error).message); }
    setBusy(false);
  };
  return (
    <section className="panel">
      <div className="phead"><h2>Domain</h2></div>
      <div className="pbody">
        <p className="muted">A name you own for this network. Its addresses become <code>rpc.</code>, <code>ws.</code>, <code>comet.</code> and <code>api.</code> under it, and the explorer moves to <code>explorer.</code>.</p>
        <div className="row">
          <input className="mono" value={d} onChange={(e) => setD(e.target.value)} placeholder="testnet.example.org" aria-label="Domain" style={{ flex: '1 1 260px' }} />
          <button className="btn primary" disabled={busy || !d} onClick={save}>Use this domain</button>
          {msg && <span className="note">{msg}</span>}
        </div>
        <label className="check"><input type="checkbox" checked={le} onChange={(e) => setLe(e.target.checked)} />HTTPS certificates from Let's Encrypt</label>
        {dns.data && (
          <>
            <p className="note">DNS: an A record for each name below, pointing at {dns.data.edge.length ? dns.data.edge.map((ip) => <code key={ip}>{ip} </code>) : 'your edge server'}. A wildcard record <code>*.{info.domain}</code> covers them all.</p>
            <table>
              <thead><tr><th>Name</th><th>Points at</th><th>DNS</th></tr></thead>
              <tbody>{dns.data.records.map((r) => (
                <tr key={r.Host}><td><code>{r.Host}</code></td><td>{r.Got?.join(', ') || <span className="muted">nothing</span>}</td>
                  <td><Status cls={r.OK ? 'ok' : 'warn'} text={r.OK ? 'Ready' : r.Got?.length ? 'Wrong address' : 'Missing'} /></td></tr>))}
              </tbody>
            </table>
            <div className="row"><button className="btn ghost" onClick={dns.reload}>Check again</button></div>
          </>
        )}
      </div>
    </section>
  );
}

function Exports({ ns, net }: { ns: string; net: Network }) {
  const [keys, setKeys] = useState(false);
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
        <div className="row">
          <select value={snap} onChange={(e) => setSnap(e.target.value)} aria-label="Node to copy" style={{ width: "auto", minWidth: 220 }}>
            <option value="">Chain data of…</option>
            {sources.map((n) => <option key={n.Name} value={n.Name}>{n.Name} ({n.Role})</option>)}
          </select>
          <button className="btn" disabled={!snap} onClick={() => setAsk(true)}><Icon name="out" />Download chain data</button>
        </div>
        <p className="note">A copy of a node's data, to start a node fast anywhere. Validators' data is never exported: it holds their signing state.</p>
      </div>
      {keys && <KeyExport ns={ns} onClose={() => setKeys(false)} />}
      {ask && (
        <Confirm title={`Download ${snap}'s chain data`} action="Download" onClose={() => setAsk(false)}
          onDo={async () => { location.href = `/api/networks/${ns}/nodes/${snap}/snapshot`; }}>
          <p>{snap} stops while its data is copied, then starts again and catches up. This can take a while on a big chain; keep the page open until the download ends.</p>
        </Confirm>
      )}
    </section>
  );
}

function KeyExport({ ns, onClose }: { ns: string; onClose: () => void }) {
  const [pw, setPw] = useState('');
  const [code, setCode] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const go = async () => {
    setBusy(true); setErr('');
    try { await api.download(`/api/networks/${ns}/keys`, { Password: pw, Code: code }, `${ns}-keys.tar.gz`); onClose(); }
    catch (e) { setErr((e as Error).message); setBusy(false); }
  };
  return (
    <Dialog title="Download private keys" onClose={onClose} footer={<>
      <button className="btn ghost" onClick={onClose}>Cancel</button>
      <button className="btn danger" disabled={busy || !pw || code.length !== 6} onClick={go}>Download keys</button>
    </>}>
      <p>Anyone with this file can sign as these validators and spend the admin and operator accounts. Store it encrypted and offline, e.g. <code>gpg -c {ns}-keys.tar.gz</code>, then delete the plain file.</p>
      <p className="note">Never start a copy of a validator while it runs here: two signers with one key get it slashed.</p>
      <div className="grid2">
        <label className="field">Password<input type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="current-password" /></label>
        <label className="field">Authenticator code<input inputMode="numeric" maxLength={6} value={code} onChange={(e) => setCode(e.target.value)} autoComplete="one-time-code" /></label>
      </div>
      {err && <p className="error">{err}</p>}
    </Dialog>
  );
}
