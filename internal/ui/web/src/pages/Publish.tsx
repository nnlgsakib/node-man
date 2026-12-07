import { useEffect, useState } from 'react';
import { api } from '../api';
import { Confirm, Status, usePoll } from '../ui';

interface Info { domain: string; letsEncrypt: boolean; publishable: string[]; publish: string[] }
interface Edge { mode: string; port: number; cloudflare: { connected: boolean; zones: string[] | null; error: string } }
interface Dns { edge: string[]; records: { Host: string; Got: string[] | null; OK: boolean }[] }

const label: Record<string, string> = {
  rpc: 'EVM JSON-RPC', ws: 'EVM WebSocket', comet: 'CometBFT RPC', api: 'REST API', explorer: 'Explorer', faucet: 'Faucet',
};

// the zone (of Cloudflare's) holding d
const zoneOf = (d: string, zones: string[]) =>
  zones.filter((z) => d === z || d.endsWith('.' + z)).sort((a, b) => b.length - a.length)[0] ?? '';

// Publish: the network's one domain, and which of its services are public under it. The rest
// stay local: no public address.
export function Publish({ ns, onSaved }: { ns: string; onSaved: () => void }) {
  const info = usePoll<Info>(`/api/networks/${ns}/info`, 600000);
  const edge = usePoll<Edge>('/api/settings/edge', 600000);
  const mode = edge.data?.mode ?? 'domain';
  const zones = edge.data?.cloudflare.zones ?? [];
  const names = usePoll<{ localhost: string; sslip?: string }>(mode === 'test' ? `/api/settings/edge/suggest?net=${ns}` : null, 600000);
  const dns = usePoll<Dns>(info.data?.domain && mode === 'domain' ? `/api/networks/${ns}/dns` : null, 60000);
  const [ready, setReady] = useState(false);
  const [domain, setDomain] = useState('');
  const [zone, setZone] = useState('');
  const [prefix, setPrefix] = useState(ns);
  const [le, setLe] = useState(true);
  const [pub, setPub] = useState<string[]>([]);
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const [ask, setAsk] = useState(false);
  useEffect(() => {
    if (ready || !info.data || !edge.data) return;
    const d = info.data.domain;
    setDomain(d); setLe(info.data.letsEncrypt); setPub(info.data.publish);
    const z = zoneOf(d, zones) || zones[0] || '';
    setZone(z);
    if (d && zoneOf(d, zones)) setPrefix(d === z ? '' : d.slice(0, -(z.length + 1)));
    setReady(true);
  }, [info.data, edge.data]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!info.data || !edge.data) return null;
  const cf = mode === 'cloudflare';
  const d = cf ? (prefix ? `${prefix}.${zone}` : zone) : domain;
  const host = (n: string) => !d ? '' : cf ? (prefix ? `${n}-${prefix.replaceAll('.', '-')}.${zone}` : `${n}.${zone}`) : `${n}.${d}`;
  const url = (n: string) => {
    const h = host(n);
    if (!h) return '';
    if (mode !== 'test') return (n === 'ws' ? 'wss://' : 'https://') + h;
    const p = edge.data!.port && edge.data!.port !== 80 ? ':' + edge.data!.port : '';
    return (n === 'ws' ? 'ws://' : 'http://') + h + p;
  };
  const toggle = (n: string) => setPub(pub.includes(n) ? pub.filter((x) => x !== n) : [...pub, n]);
  const save = async (list: string[]) => {
    setBusy(true); setMsg('');
    try {
      await api.put(`/api/networks/${ns}/domain`, { Domain: d || info.data!.domain, LetsEncrypt: le, Publish: list });
      setPub(list); setMsg(list.length ? 'Saved' : 'Unpublished: nothing is public'); info.reload(); dns.reload(); onSaved();
    } catch (e) { setMsg((e as Error).message); }
    setBusy(false);
  };
  const live = info.data.publish;
  const changed = pub.length !== live.length || pub.some((n) => !live.includes(n));
  return (
    <section className="panel">
      <div className="phead"><h2>Domain and publishing</h2>
        <span className="note">{cf ? 'Through Cloudflare Tunnel' : mode === 'test' ? 'Test names, plain HTTP' : "Your domain, DNS to the edge server"} (<a href="#/settings">change</a>)</span></div>
      <div className="pbody">
        {cf ? (
          !zones.length ? <p className="note warn">Connect Cloudflare in <a href="#/settings">Settings</a> first.</p> :
            <div className="grid2">
              <label className="field">Cloudflare domain
                <select value={zone} onChange={(e) => setZone(e.target.value)}>{zones.map((z) => <option key={z}>{z}</option>)}</select></label>
              <label className="field">Network name in it<input className="mono" value={prefix} onChange={(e) => setPrefix(e.target.value.toLowerCase())} placeholder="empty: the domain itself" />
                <span className="hint">Addresses look like <code>{host('rpc') || 'rpc-…'}</code></span></label>
            </div>
        ) : (
          <>
            <label className="field">Domain<input className="mono" value={domain} onChange={(e) => setDomain(e.target.value.toLowerCase())} placeholder={mode === 'test' ? `${ns}.localhost` : 'testnet.example.org'} />
              <span className="hint">Addresses look like <code>{host('rpc') || 'rpc.…'}</code></span></label>
            {names.data && (
              <div className="row">
                <span className="muted">Test names:</span>
                <button className="btn ghost" onClick={() => setDomain(names.data!.localhost)} title="Works on this machine: browsers resolve any .localhost name">{names.data.localhost}</button>
                {names.data.sslip && <button className="btn ghost" onClick={() => setDomain(names.data!.sslip!)} title="Works on any machine that reaches the edge server">{names.data.sslip}</button>}
              </div>)}
            {mode === 'domain' && <label className="check"><input type="checkbox" checked={le} onChange={(e) => setLe(e.target.checked)} />HTTPS certificates from Let's Encrypt</label>}
          </>
        )}
        <table>
          <thead><tr><th>Public</th><th>Service</th><th>Address</th><th>Now</th></tr></thead>
          <tbody>{info.data.publishable.map((n) => (
            <tr key={n}>
              <td><input type="checkbox" checked={pub.includes(n)} onChange={() => toggle(n)} aria-label={`Publish ${label[n] ?? n}`} /></td>
              <td>{label[n] ?? n}</td>
              <td>{pub.includes(n) ? <code>{url(n)}</code> : <span className="muted">local only</span>}</td>
              <td>{live.includes(n) && info.data!.domain ? <Status cls="ok" text="Public" /> : <Status cls="" text="Local" />}</td>
            </tr>))}
          </tbody>
        </table>
        <p className="note">Unticked services keep running for the cluster and your own nodes, with no public address.{cf && ' Cloudflare DNS and the tunnel follow by themselves.'}</p>
        {cf && edge.data.cloudflare.error && <p className="note warn">Cloudflare: {edge.data.cloudflare.error}</p>}
        <div className="row">
          <button className="btn primary" disabled={busy || !d || (!changed && d === info.data.domain)} onClick={() => save(pub)}>Save changes</button>
          {live.length > 0 && info.data.domain && <button className="btn danger" disabled={busy} onClick={() => setAsk(true)}>Unpublish all</button>}
          {busy && <span className="note">Working…</span>}
          {msg && <span className="note">{msg}</span>}
        </div>
        {ask && (
          <Confirm title="Unpublish all" action="Unpublish all" danger onClose={() => setAsk(false)} onDo={() => save([])}>
            <p>Every service of {ns} loses its public address{cf ? ', its Cloudflare DNS record and tunnel route' : ''}. The nodes, explorer and faucet keep running; tick services again to publish them.</p>
          </Confirm>)}
        {dns.data && dns.data.records.length > 0 && (
          <>
            <p className="note">DNS: an A record for each name, pointing at {dns.data.edge.length ? dns.data.edge.map((ip) => <code key={ip}>{ip} </code>) : 'your edge server'}. A wildcard <code>*.{info.data.domain}</code> covers them all.</p>
            <table>
              <thead><tr><th>Name</th><th>Points at</th><th>DNS</th></tr></thead>
              <tbody>{dns.data.records.map((r) => (
                <tr key={r.Host}><td><code>{r.Host}</code></td><td>{r.Got?.join(', ') || <span className="muted">nothing</span>}</td>
                  <td><Status cls={r.OK ? 'ok' : 'warn'} text={r.OK ? 'Ready' : r.Got?.length ? 'Wrong address' : 'Missing'} /></td></tr>))}
              </tbody>
            </table>
          </>)}
      </div>
    </section>
  );
}
