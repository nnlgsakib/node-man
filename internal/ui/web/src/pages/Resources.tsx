import { useRef, useState, type MouseEvent, type ReactNode } from 'react';
import type { App, Server } from '../api';
import { bytes, cores, usePoll } from '../ui';

// What uses the servers: every chain node, explorer part, faucet, node-man's own parts and the
// system, as blocks in their server's bar and as a ranked list with the last hour.

type Metric = 'CPU' | 'Mem' | 'Disk' | 'Net';
const word = (m: Metric) => ({ CPU: 'CPU', Mem: 'memory', Disk: 'disk', Net: 'network' })[m];
const metrics: [Metric, string][] = [['CPU', 'CPU'], ['Mem', 'Memory'], ['Disk', 'Disk'], ['Net', 'Network']];
const kinds: [App['Kind'], string][] = [['node', 'Chain nodes'], ['explorer', 'Explorer'], ['faucet', 'Faucet'], ['node-man', 'node-man'], ['system', 'System']];
const order = (a: App) => kinds.findIndex(([k]) => k === a.Kind);

const titles: Record<string, string> = {
  'explorer-db': 'Explorer database', 'explorer-backend': 'Explorer indexer and API', 'explorer-frontend': 'Explorer website',
  'explorer-verifier': 'Explorer contract verifier', faucet: 'Faucet',
  'node-man-ui': 'node-man dashboard', 'node-man': 'node-man operator', cloudflared: 'Cloudflare tunnel',
  traefik: 'Web entry (Traefik)', coredns: 'Cluster DNS', 'metrics-server': 'Usage metrics', 'local-path-provisioner': 'Disk provisioner',
  server: 'Linux and Kubernetes', system: 'System',
};
const title = (a: App) => titles[a.Name] ?? (a.Name.startsWith('svclb-') ? 'Web ports' : a.Name);
const key = (a: App) => `${a.Server}/${a.Namespace}/${a.Name}`;
const link = (a: App) => a.Kind === 'node' ? `#/n/${a.Namespace}/node/${a.Name}`
  : a.Namespace && (a.Kind === 'explorer' || a.Kind === 'faucet') ? `#/n/${a.Namespace}/explorer` : '';

const rate = (n: number) => (n < 1 ? '0 B' : bytes(Math.round(n))) + '/s';
const cpu = (n: number) => (n === 0 ? '0' : n < 0.01 ? '<0.01' : n < 10 ? n.toFixed(2) : n.toFixed(1)) + ' cores';
const value = (a: App, m: Metric) => (m === 'Net' ? a.Rx + a.Tx : m === 'Disk' ? Math.max(0, a.Disk) : a[m]);
const show = (m: Metric, v: number) => (m === 'CPU' ? cpu(v) : m === 'Net' ? rate(v) : bytes(v));
const text = (a: App, m: Metric) => (m === 'Disk' && a.Disk < 0 ? 'not measured yet' : show(m, value(a, m)));

// The system's parts of each server as one, unless asked for.
function fold(apps: App[]): App[] {
  const sys: Record<string, App> = {};
  const rest = apps.filter((a) => {
    if (a.Kind !== 'system') return true;
    const s = (sys[a.Server] ??= { ...a, Namespace: '', Name: 'system', CPU: 0, Mem: 0, Disk: 0, Rx: 0, Tx: 0, Trend: undefined });
    s.CPU += a.CPU; s.Mem += a.Mem; s.Disk += Math.max(0, a.Disk); s.Rx += a.Rx; s.Tx += a.Tx;
    return false;
  });
  return [...rest, ...Object.values(sys)];
}

interface Tip { x: number; y: number; body: ReactNode }
function useTip() {
  const [tip, setTip] = useState<Tip | null>(null);
  return {
    at: (e: MouseEvent, body: ReactNode) => setTip({ x: e.clientX, y: e.clientY, body }),
    hide: () => setTip(null),
    el: tip && <div className="utip" style={{ left: Math.min(tip.x + 14, innerWidth - 250), top: Math.min(tip.y + 14, innerHeight - 170) }}>{tip.body}</div>,
  };
}

function About({ a }: { a: App }) {
  return (
    <>
      <b><i className={'key ' + a.Kind} />{title(a)}</b>
      <span className="muted">{a.Namespace ? `${a.Namespace}, on ${a.Server}` : `on ${a.Server}`}</span>
      <dl>{metrics.map(([m, l]) => <div key={m}><dt>{l}</dt><dd>{text(a, m)}</dd></div>)}</dl>
    </>
  );
}

// ServerBar: a line for how full the server is, and under it the part in use, split by who uses it.
function ServerBar({ s, apps, m, max, linked }: { s: Server; apps: App[]; m: Metric; max: number; linked: boolean }) {
  const tip = useTip();
  const total = m === 'CPU' ? s.CPU : m === 'Mem' ? s.Mem : m === 'Disk' ? s.Disk : max;
  const list = apps.filter((a) => value(a, m) > 0).sort((a, b) => order(a) - order(b) || value(b, m) - value(a, m));
  const used = list.reduce((t, a) => t + value(a, m), 0);
  const full = Math.min(100, (used / (total || used || 1)) * 100);
  return (
    <div className="userver">
      <div className="uhead">
        {linked ? <a href={`#/servers/${s.Name}`}>{s.Name}</a> : <b>{s.Name}</b>}
        <span className="muted">{!apps.length ? 'no figures: the server does not answer'
          : m === 'Net' ? `${rate(used)} in and out` : `${show(m, used).replace(' cores', '')} of ${m === 'CPU' ? cores(total).replace('.0', '') : bytes(total)}, ${full < 1 ? '<1' : Math.round(full)}%`}</span>
      </div>
      <span className="ufull">{used > 0 && <i className={full >= 90 ? 'bad' : full >= 75 ? 'warn' : ''} style={{ width: full + '%' }} />}</span>
      <div className="ubar" role="img" aria-label={`${s.Name}: ${list.map((a) => `${title(a)} ${text(a, m)}`).join(', ')}`} onMouseLeave={tip.hide}>
        {list.map((a) => {
          const w = (value(a, m) / used) * 100;
          return (
            <span key={key(a)} className={'useg ' + a.Kind} style={{ width: w + '%' }} onMouseMove={(e) => tip.at(e, <About a={a} />)}
              onClick={() => { if (link(a)) location.hash = link(a); }} data-link={link(a) ? '' : undefined}>
              <em>{a.Kind === 'node' ? a.Name : title(a)}</em>
            </span>
          );
        })}
      </div>
      {tip.el}
    </div>
  );
}

// Trend: the last hour of one thing, with the moment under the pointer.
export function Trend({ a, m, tall }: { a: App; m: 'CPU' | 'Mem' | 'Net'; tall?: boolean }) {
  const [at, setAt] = useState<number | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const t = a.Trend?.T ?? [], v = a.Trend?.[m] ?? [];
  if (t.length < 2) return <span className="note">{tall ? 'The first hour is being recorded.' : ''}</span>;
  const w = 300, h = tall ? 90 : 28, end = t[t.length - 1];
  const span = Math.min(3600, Math.max(300, end - t[0])), x = (i: number) => ((t[i] - (end - span)) / span) * w; // the hour, or what there is of it
  const top = Math.max(...v) || 1, y = (n: number) => h - 2 - (n / top) * (h - 5);
  const pts = v.map((n, i) => `${x(i).toFixed(1)},${y(n).toFixed(1)}`).join(' ');
  const move = (e: MouseEvent) => {
    const r = box.current!.getBoundingClientRect(), px = ((e.clientX - r.left) / r.width) * w;
    setAt(t.reduce((best, _, i) => (Math.abs(x(i) - px) < Math.abs(x(best) - px) ? i : best), 0));
  };
  return (
    <div className={'utrend' + (tall ? ' tall' : '')}>
      {tall && <span className="note utop">{show(m, top)}</span>}
      <div ref={box} className="uplot" onMouseMove={move} onMouseLeave={() => setAt(null)}>
        <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" style={{ height: h }} role="img" aria-label={`Last hour: now ${show(m, v[v.length - 1])}, highest ${show(m, top)}`}>
          {tall && <polygon className={'area ' + a.Kind} points={`${x(0)},${h} ${pts} ${w},${h}`} />}
          <polyline className={'line ' + a.Kind} points={pts} vectorEffect="non-scaling-stroke" />
        </svg>
        {at !== null && <><i className="ucross" style={{ left: (x(at) / w) * 100 + '%' }} /><i className={'udot ' + a.Kind} style={{ left: (x(at) / w) * 100 + '%', top: y(v[at]) }} /></>}
      </div>
      {tall && <span className="note urow"><span>{span > 3500 ? 'an hour ago' : `${Math.round(span / 60)} min ago`}</span><span>now</span></span>}
      {at !== null && <span className="uread">{show(m, v[at])}, {new Date(t[at] * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</span>}
    </div>
  );
}

function Cell({ a, m, max }: { a: App; m: Metric; max: number }) {
  return (
    <td className="num ucell">
      <span>{m === 'Disk' && a.Disk < 0 ? '–' : show(m, value(a, m))}</span>
      <span className="umini"><i className={a.Kind} style={{ width: max ? (value(a, m) / max) * 100 + '%' : 0 }} /></span>
    </td>
  );
}

// Usage: the bars and the list, for everything, one server or one network.
export function Usage({ server, network }: { server?: string; network?: string }) {
  const apps = usePoll<App[]>('/api/usage', 15000);
  const servers = usePoll<Server[]>('/api/servers', 15000);
  const [m, setM] = useState<Metric>('CPU');
  const [parts, setParts] = useState(false);
  if (apps.error) return <p className="error">{apps.error}</p>;
  if (!apps.data || !servers.data) return <p className="muted">Loading…</p>;
  const mine = apps.data.filter((a) => (!server || a.Server === server) && (!network || a.Namespace === network));
  const list = (parts ? mine : fold(mine)).sort((a, b) => value(b, m) - value(a, m));
  const on = servers.data.filter((s) => (server ? s.Name === server : !network || mine.some((a) => a.Server === s.Name)));
  const at = (s: string) => list.filter((a) => a.Server === s);
  const net = Math.max(...on.map((s) => at(s.Name).reduce((t, a) => t + a.Rx + a.Tx, 0)), 1);
  const max = Object.fromEntries(metrics.map(([k]) => [k, Math.max(...list.map((a) => value(a, k)), 0)])) as Record<Metric, number>;
  const used = kinds.filter(([k]) => list.some((a) => a.Kind === k));
  if (!mine.length) return <div className="panel empty">No figures yet. They come every 30 seconds, for everything that runs.</div>;
  return (
    <>
      <div className="row">
        <div className="seg" role="group" aria-label="Show">
          {metrics.map(([k, l]) => <button key={k} className={m === k ? 'on' : ''} aria-pressed={m === k} onClick={() => setM(k)}>{l}</button>)}
        </div>
        <div className="ulegend grow">{used.map(([k, l]) => <span key={k}><i className={'key ' + k} />{l}</span>)}</div>
        {!network && <label className="check"><input type="checkbox" checked={parts} onChange={(e) => setParts(e.target.checked)} />Show the system's parts</label>}
      </div>
      <section className="panel">
        <div className="phead"><h2>{server ? 'This server' : 'Servers'}</h2>
          <span className="note">{network ? `Line: how much of the server ${network} takes. Bar: its parts` : 'Line: how full the server is. Bar: who uses it'}</span></div>
        <div className="pbody">{on.map((s) => <ServerBar key={s.Name} s={s} apps={at(s.Name)} m={m} max={net} linked={!server} />)}</div>
      </section>
      <section className="panel tbl">
        <div className="phead"><h2>What runs</h2><span className="note">Most {word(m)} first</span></div>
        <table>
          <thead><tr><th>Name</th>{!server && <th>Server</th>}{metrics.map(([k, l]) => (
            <th key={k} className="num" aria-sort={m === k ? 'descending' : undefined}><button className={'sort' + (m === k ? ' on' : '')} onClick={() => setM(k)}>{l}</button></th>))}
            <th>Last hour{m === 'Disk' ? '' : `, ${word(m)}`}</th></tr></thead>
          <tbody>
            {list.map((a) => (
              <tr key={key(a)}>
                <td><span className="uname"><i className={'key ' + a.Kind} />{link(a) ? <a href={link(a)}>{title(a)}</a> : title(a)}</span>
                  <div className="note">{[a.Role, network ? '' : a.Namespace].filter(Boolean).join(', ')}</div></td>
                {!server && <td><a href={`#/servers/${a.Server}`}>{a.Server}</a></td>}
                {metrics.map(([k]) => <Cell key={k} a={a} m={k} max={max[k]} />)}
                <td className="uspark">{m !== 'Disk' && <Trend a={a} m={m} />}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </>
  );
}

// NodeUsage: one chain node's own hour, on its page.
export function NodeUsage({ ns, name }: { ns: string; name: string }) {
  const apps = usePoll<App[]>('/api/usage', 15000);
  const a = apps.data?.find((x) => x.Kind === 'node' && x.Namespace === ns && x.Name === name);
  if (!a) return null;
  return (
    <div className="panel">
      <div className="phead"><h2>Resources</h2><a href={`#/n/${ns}/resources`}>Compare with the rest of {ns}</a></div>
      <div className="pbody"><div className="grid3">
        {([['CPU', 'CPU', cpu(a.CPU)], ['Mem', 'Memory', bytes(a.Mem)], ['Net', 'Network', `${rate(a.Rx)} in, ${rate(a.Tx)} out`]] as const).map(([m, l, now]) => (
          <div key={m} className="ubig"><span className="muted">{l}</span><b>{now}</b><Trend a={a} m={m} tall /></div>))}
      </div></div>
    </div>
  );
}

export function Resources() {
  return (
    <div className="page">
      <div className="head"><div>
        <h1>Resources</h1>
        <p className="sub">What each node, explorer, faucet and system part uses, live, with the last hour</p>
      </div></div>
      <Usage />
    </div>
  );
}
