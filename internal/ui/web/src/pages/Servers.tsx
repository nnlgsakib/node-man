import { useState } from 'react';
import { api, type Server } from '../api';
import { Confirm, Dialog, Icon, Meter, Spark, Status, StreamLog, bytes, cores, phaseOf, usePoll } from '../ui';
import { Rack } from './Overview';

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
  const [useKey, setUseKey] = useState(false);
  const [log, setLog] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const go = async () => {
    setBusy(true); setErr(''); setLog('');
    try {
      await api.stream('POST', '/api/servers', { ...f, Port: Number(f.Port) || 22, Password: useKey ? '' : f.Password, Key: useKey ? f.Key : '' }, setLog);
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
      {ask === 'remove' && (
        <Confirm title={`Remove ${name}`} action="Remove server" danger typed={name} onClose={() => setAsk(null)}
          onDo={async () => { await api.del(`/api/servers/${name}`); location.hash = '#/servers'; }}>
          <p>The server leaves the cluster; its other workloads move elsewhere. It must have no nodes left. The agent stays installed on the machine (<code>k3s-agent-uninstall.sh</code> there removes it).</p>
        </Confirm>
      )}
    </div>
  );
}
