import { useEffect, useState } from 'react';
import { api, type Server } from '../api';
import { Confirm, Dialog, Icon, Meter, Spark, Status, StreamLog, bytes, cores, phaseOf, usePoll } from '../ui';
import { Rack } from './Overview';
import { Usage } from './Resources';

export function Servers() {
  const servers = usePoll<Server[]>('/api/servers', 15000);
  const [adding, setAdding] = useState(false);
  return (
    <div className="page">
      <div className="head">
        <div>
          <h1>Servers</h1>
          <p className="sub">The machines your nodes run on. A node stays on its server, with its data.</p>
        </div>
        <button className="btn primary" onClick={() => setAdding(true)}><Icon name="plus" />Add server</button>
      </div>
      {servers.error && <p className="error">{servers.error}</p>}
      <Rack servers={servers.data ?? []} />
      <div className="panel tbl">
        <table>
          <thead><tr><th>Server</th><th>State</th><th>Address</th><th>System</th><th className="num">CPU</th><th className="num">Memory</th><th className="num">Disk</th><th className="num">Nodes</th></tr></thead>
          <tbody>
            {(servers.data ?? []).map((s) => (
              <tr key={s.Name}>
                <td><a href={`#/servers/${s.Name}`}>{s.Name}</a>{s.Control && <span className="tag" style={{ marginLeft: 8 }}>control plane</span>}</td>
                <td><Status cls={s.Ready ? (s.Cordoned ? 'warn' : 'ok') : 'bad'} text={s.Ready ? (s.Cordoned ? 'No new nodes' : 'Ready') : 'Not ready'} /></td>
                <td className="mono">{s.PublicIP || s.IP}</td>
                <td className="muted">{s.OS}</td>
                <td className="num">{cores(s.CPU)}</td>
                <td className="num">{bytes(s.Mem)}</td>
                <td className="num">{s.Disk ? bytes(s.Disk) : '–'}</td>
                <td className="num">{s.Nodes?.length ?? 0}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {adding && <AddServer onClose={() => { setAdding(false); servers.reload(); }} />}
    </div>
  );
}

// AddServer: SSH in with a password or key (used once, never stored), install the cluster agent.
function AddServer({ onClose }: { onClose: () => void }) {
  const [f, setF] = useState({ Name: '', Host: '', Port: '22', User: 'root', Password: '', Key: '', PublicIP: '' });
  const [fw, setFw] = useState(true);
  const [useKey, setUseKey] = useState(false);
  const [log, setLog] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const go = async () => {
    setBusy(true); setErr(''); setLog('');
    try {
      await api.stream('POST', '/api/servers', { ...f, Port: Number(f.Port) || 22, Password: useKey ? '' : f.Password, Key: useKey ? f.Key : '', Firewall: fw }, setLog);
    } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };
  const done = log.trim().endsWith('done');
  return (
    <Dialog title="Add server" onClose={onClose} wide={!!log} footer={done
      ? <button className="btn primary" onClick={onClose}>Close</button>
      : <>
        <button className="btn ghost" onClick={onClose}>Cancel</button>
        <button className="btn primary" onClick={go} disabled={busy || !f.Name || !f.Host || !(useKey ? f.Key : f.Password)}>
          {busy ? 'Installing…' : 'Connect and install'}
        </button>
      </>}>
      {!log && <>
        <p className="muted">node-man logs in over SSH and installs the cluster agent (k3s). The password or key is used for this only and is not stored.</p>
        <div className="grid2">
          <label className="field">Name<input value={f.Name} onChange={set('Name')} placeholder="vps4" required />
            <span className="hint">Lowercase letters, digits, dashes</span></label>
          <label className="field">IP address or host<input value={f.Host} onChange={set('Host')} placeholder="203.0.113.4" required /></label>
          <label className="field">SSH user<input value={f.User} onChange={set('User')} /></label>
          <label className="field">SSH port<input value={f.Port} onChange={set('Port')} inputMode="numeric" /></label>
        </div>
        <label className="check"><input type="checkbox" checked={useKey} onChange={(e) => setUseKey(e.target.checked)} />Log in with an SSH key instead of a password</label>
        {useKey
          ? <label className="field">Private key<textarea value={f.Key} onChange={set('Key')} placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" /></label>
          : <label className="field">Password<input type="password" value={f.Password} onChange={set('Password')} autoComplete="off" />
            <span className="hint">Not root? The user needs sudo; the same password is used for it.</span></label>}
        <label className="field">Public IP (optional)<input value={f.PublicIP} onChange={set('PublicIP')} placeholder="same as the address" />
          <span className="hint">Where other servers and the internet reach it, if not the address above</span></label>
        <label className="check"><input type="checkbox" checked={fw} onChange={(e) => setFw(e.target.checked)} />Set up its firewall (ufw): only SSH, HTTPS, chain p2p and cluster traffic get in</label>
        <p className="note">Untick for a machine that already runs other services with its own firewall. Time sync is always turned on: block times need correct clocks.</p>
      </>}
      {log && <StreamLog text={log} />}
      {err && <p className="error">{err}</p>}
    </Dialog>
  );
}

export function ServerPage({ name }: { name: string }) {
  const servers = usePoll<Server[]>('/api/servers', 15000);
  const [ask, setAsk] = useState<'remove' | null>(null);
  const s = servers.data?.find((x) => x.Name === name);
  if (!servers.data) return <div className="page"><p className="muted">Loading…</p></div>;
  if (!s) return <div className="page"><p>No server {name}. <a href="#/servers">All servers</a></p></div>;
  const h = s.History ?? [];
  return (
    <div className="page">
      <div className="head">
        <div>
          <p className="muted"><a href="#/servers">Servers</a></p>
          <h1>{s.Name}</h1>
          <p className="sub"><span className="mono">{s.PublicIP || s.IP}</span>, {s.OS}, Kubernetes {s.Version}</p>
        </div>
        <div className="row">
          <button className="btn" onClick={() => api.post(`/api/servers/${name}/cordon`, { On: !s.Cordoned }).then(servers.reload)}>
            <Icon name={s.Cordoned ? 'play' : 'ban'} />{s.Cordoned ? 'Allow new nodes' : 'Stop new nodes here'}
          </button>
          {!s.Control && <button className="btn danger" onClick={() => setAsk('remove')}><Icon name="trash" />Remove</button>}
        </div>
      </div>
      <div className="grid3">
        {([['CPU', s.CPUUsed, s.CPU, cores, 'CPU'], ['Memory', s.MemUsed, s.Mem, bytes, 'Mem'], ['Disk', s.DiskUsed, s.Disk, bytes, 'Disk']] as const).map(([l, u, t, f, k]) => (
          <div key={l} className="panel" style={{ padding: 16, display: 'flex', flexDirection: 'column', gap: 10 }}>
            <Meter label={l} used={u} total={t} fmt={f} />
            <Spark data={h} k={k} color="var(--action)" />
            <span className="note">{f(u)} of {f(t)}, last hour shown</span>
          </div>
        ))}
      </div>
      <section className="panel tbl">
        <div className="phead"><h2>Nodes on this server</h2><span className="note">{s.Pods} pods running</span></div>
        {s.Nodes?.length ? (
          <table>
            <thead><tr><th>Node</th><th>Network</th><th>Role</th><th>State</th></tr></thead>
            <tbody>{s.Nodes.map((n) => (
              <tr key={n.Network + n.Name}>
                <td>{n.Name}</td><td><a href={`#/n/${n.Network}`}>{n.Network}</a></td><td>{n.Role}</td>
                <td><Status {...phaseOf({ Phase: n.Phase, CatchingUp: n.CatchingUp, Alerts: n.Alerts ? ['x'] : null })} /></td>
              </tr>))}
            </tbody>
          </table>
        ) : <div className="empty">No nodes here yet. Add one from a network's Nodes tab.</div>}
      </section>
      <Usage server={name} />
      <Firewall name={name} />
      {ask === 'remove' && (
        <Confirm title={`Remove ${name}`} action="Remove server" danger typed={name} onClose={() => setAsk(null)}
          onDo={async () => { await api.del(`/api/servers/${name}`); location.hash = '#/servers'; }}>
          <p>The server leaves the cluster; its other workloads move elsewhere. It must have no nodes left. The agent stays installed on the machine (<code>k3s-agent-uninstall.sh</code> there removes it).</p>
        </Confirm>
      )}
    </div>
  );
}

interface Fw { rules: { HTTPS: boolean; P2P: boolean; SSHFrom: string; SSHPort: number }; p2p: string; locked: string[] }

// Firewall: this server's public ports. Closed ones are dropped before anything else on the
// server sees them; the cluster's own ports stay open whatever is set here.
function Firewall({ name }: { name: string }) {
  const [fw, setFw] = useState<Fw | null>(null);
  const [r, setR] = useState<Fw['rules'] | null>(null);
  const [limit, setLimit] = useState(false);
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => { api.get(`/api/servers/${name}/firewall`).then((x: Fw) => { setFw(x); setR(x.rules); setLimit(!!x.rules.SSHFrom); }); }, [name]);
  if (!fw || !r) return null;
  const save = async () => {
    setBusy(true); setMsg('');
    try { await api.put(`/api/servers/${name}/firewall`, { ...r, SSHFrom: limit ? r.SSHFrom : '' }); setFw({ ...fw, rules: { ...r, SSHFrom: limit ? r.SSHFrom : '' } }); setMsg('Applied on the server'); }
    catch (e) { setMsg((e as Error).message); }
    setBusy(false);
  };
  return (
    <section className="panel">
      <div className="phead"><h2>Firewall</h2><span className="note">Public ports of this server</span></div>
      <div className="pbody">
        <label className="check"><input type="checkbox" checked={r.HTTPS} onChange={(e) => setR({ ...r, HTTPS: e.target.checked })} />
          Web, ports 80 and 443: RPC, explorers, faucets, this dashboard. Close it on servers that are not the edge, or behind Cloudflare Tunnel.</label>
        <label className="check"><input type="checkbox" checked={r.P2P} onChange={(e) => setR({ ...r, P2P: e.target.checked })} />
          Chain p2p, ports {fw.p2p}: bootstrap nodes and relays on this server.</label>
        <label className="check"><input type="checkbox" checked={limit} onChange={(e) => setLimit(e.target.checked)} />
          SSH only from one address (IPv4; SSH over IPv6 closes)</label>
        {limit && (
          <div className="grid2">
            <label className="field">From<input className="mono" value={r.SSHFrom} onChange={(e) => setR({ ...r, SSHFrom: e.target.value })} placeholder="203.0.113.4 or 203.0.113.0/24" />
              <span className="hint">Your own address. A wrong one locks you out of SSH; the dashboard can still open it again.</span></label>
            <label className="field">SSH port<input inputMode="numeric" value={r.SSHPort} onChange={(e) => setR({ ...r, SSHPort: Number(e.target.value) || 22 })} /></label>
          </div>)}
        <p className="note">Always open, not changeable here: {fw.locked.join(', ')}.</p>
        <div className="row">
          <button className="btn primary" disabled={busy || (limit && !r.SSHFrom)} onClick={save}>Apply</button>
          {busy && <span className="note">Applying on {name}…</span>}
          {msg && <span className="note">{msg}</span>}
        </div>
      </div>
    </section>
  );
}
