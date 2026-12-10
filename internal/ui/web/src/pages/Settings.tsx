import { useEffect, useState } from 'react';
import { api, mode as ui } from '../api';
import { Status } from '../ui';

export function Settings() {
  const [url, setUrl] = useState('');
  const [hasToken, setHasToken] = useState(false);
  const [token, setToken] = useState('');
  const [msg, setMsg] = useState('');
  const [pw, setPw] = useState({ Old: '', New: '', Code: '' });
  const [pwMsg, setPwMsg] = useState('');
  const [host, setHost] = useState('');
  const [hostMsg, setHostMsg] = useState('');
  useEffect(() => { api.get('/api/settings').then((s) => { setUrl(s.serverURL); setHasToken(s.joinToken); setHost(s.dashboardHost || ''); }); }, []);
  return (
    <div className="page" style={{ maxWidth: 820 }}>
      <div className="head"><div><h1>Settings</h1></div></div>
      <PublicAccess />
      <section className="panel">
        <div className="phead"><h2>Dashboard address</h2></div>
        <div className="pbody">
          <p className="muted">A name for this dashboard, served the way Public access says: Let's Encrypt (point its A record at your edge server first), Cloudflare (DNS made for you) or plain HTTP for a test name.</p>
          <div className="row">
            <input className="mono" value={host} onChange={(e) => setHost(e.target.value)} placeholder="dashboard.example.org" aria-label="Dashboard address" style={{ flex: '1 1 260px' }} />
            <button className="btn primary" disabled={!host} onClick={() => api.put('/api/settings/dashboard', { Host: host }).then(() => setHostMsg(`Saved. Open ${host}`)).catch((e) => setHostMsg(e.message))}>Save</button>
            {hostMsg && <span className="note">{hostMsg}</span>}
          </div>
        </div>
      </section>
      <section className="panel">
        <div className="phead"><h2>Joining new servers</h2></div>
        <div className="pbody">
          <p className="muted">New servers join through the control plane. Leave both empty: node-man finds them on it when you add a server (its IP, port 6443, and its join token) and keeps them here. Set them only when servers must use another address (a private network, a load balancer).</p>
          <label className="field">Cluster address<input className="mono" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="found when adding a server" />
            <span className="hint">Its public IP, port 6443</span></label>
          <label className="field">Join token<input type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder={hasToken ? 'Set (enter a new one to replace it)' : 'found when adding a server'} autoComplete="off" />
            <span className="hint">On that server: <code>cat /var/lib/rancher/k3s/server/node-token</code></span></label>
          <div className="row">
            <button className="btn primary" onClick={() => api.put('/api/settings', { ServerURL: url, JoinToken: token })
              .then(() => { setMsg('Saved'); setToken(''); if (token) setHasToken(true); }).catch((e) => setMsg(e.message))}>Save</button>
            {msg && <span className="note">{msg}</span>}
          </div>
        </div>
      </section>
      <Alerts />
      <Storage />
      <section className="panel">
        <div className="phead"><h2>Password</h2></div>
        <div className="pbody">
          <div className="grid3">
            <label className="field">Current password<input type="password" value={pw.Old} onChange={(e) => setPw({ ...pw, Old: e.target.value })} autoComplete="current-password" /></label>
            <label className="field">New password<input type="password" value={pw.New} onChange={(e) => setPw({ ...pw, New: e.target.value })} minLength={12} autoComplete="new-password" /></label>
            <label className="field">Authenticator code<input inputMode="numeric" maxLength={6} value={pw.Code} onChange={(e) => setPw({ ...pw, Code: e.target.value })} autoComplete="one-time-code" /></label>
          </div>
          <div className="row">
            <button className="btn primary" onClick={() => api.post('/api/password', pw).then(() => { setPwMsg('Changed. Log in again.'); setTimeout(() => location.reload(), 1500); }).catch((e) => setPwMsg(e.message))}>Change password</button>
            {pwMsg && <span className="note">{pwMsg}</span>}
          </div>
          <p className="note">Lost the authenticator? On the cluster: <code>kubectl -n node-man edit secret node-man-ui</code>, remove <code>password</code> and <code>totp</code>, restart the dashboard, and set it up again with the new setup token from its log.</p>
        </div>
      </section>
    </div>
  );
}

const presets: Record<string, string> = {
  Telegram: '{"chat_id":"<chat id>","text":{{json .Text}}}',
  Discord: '{"content":{{json .Text}}}',
  Slack: '{"text":{{json .Text}}}',
};

interface AlertSettings {
  url: boolean; body: string; heartbeat: boolean;
  backups: { Name: string; Location: string; Error: string; Time: string; Size: string }[] | null;
}

// Alerts: the webhook alerts go to, and the heartbeat an outside service watches (it alerts
// when the pings stop: the control plane died or a chain halted). Then the control plane's backups.
function Alerts() {
  const [s, setS] = useState<AlertSettings | null>(null);
  const [f, setF] = useState({ URL: '', Body: '', Heartbeat: '' });
  const [msg, setMsg] = useState('');
  const load = () => api.get<AlertSettings>('/api/settings/alerts').then((x) => { setS(x); setF({ URL: '', Body: x.body, Heartbeat: '' }); });
  useEffect(() => { load(); }, []);
  if (!s) return null;
  const save = () => api.put('/api/settings/alerts', f).then(() => { setMsg('Saved; the operator restarts to use them'); load(); }).catch((e) => setMsg(e.message));
  const newest = s.backups?.[0];
  const old = newest && Date.now() - new Date(newest.Time).getTime() > 12 * 3600e3;
  return (
    <>
      <section className="panel">
        <div className="phead"><h2>Alerts</h2></div>
        <div className="pbody">
          <label className="field">Webhook<input type="password" value={f.URL} onChange={(e) => setF({ ...f, URL: e.target.value })} autoComplete="off"
            placeholder={s.url ? 'Set (enter a new one to replace it, - to remove)' : 'https://api.telegram.org/bot<token>/sendMessage'} />
            <span className="hint">Where alerts go: a Telegram bot, a Discord or Slack webhook</span></label>
          <label className="field">Message
            <textarea className="mono" rows={2} value={f.Body} onChange={(e) => setF({ ...f, Body: e.target.value })} placeholder='{"text":{{json .Text}}}' />
            <span className="hint">JSON sent, with <code>{'{{json .Text}}'}</code> for the text. Start from:{' '}
              {Object.entries(presets).map(([k, v]) => <button key={k} className="btn ghost" onClick={() => setF({ ...f, Body: v })}>{k}</button>)}</span></label>
          <label className="field">Heartbeat<input type="password" value={f.Heartbeat} onChange={(e) => setF({ ...f, Heartbeat: e.target.value })} autoComplete="off"
            placeholder={s.heartbeat ? 'Set (enter a new one to replace it, - to remove)' : 'https://hc-ping.com/<key>/{network}'} />
            <span className="hint">Pinged every minute while the chains make blocks. An outside service (healthchecks.io, free) alerts you when the pings stop: that catches what these alerts can't, like this server dying. <code>{'{network}'}</code> in it: one check per network.</span></label>
          <div className="row">
            <button className="btn primary" onClick={save}>Save</button>
            <button className="btn" disabled={!s.url} onClick={() => api.post('/api/settings/alerts/test').then(() => setMsg('Test alert sent')).catch((e) => setMsg(e.message))}>Send a test alert</button>
            {msg && <span className="note">{msg}</span>}
          </div>
        </div>
      </section>
      <section className="panel">
        <div className="phead"><h2>Control-plane backups</h2></div>
        <div className="pbody">
          {!newest
            ? <p className="error">No backups. If this server dies, the cluster's state and every key stored in it are gone. Turn on k3s etcd snapshots (guide, section 3.2).</p>
            : <>
                <p className={old ? 'error' : 'muted'}>Newest: {new Date(newest.Time).toLocaleString()}{old ? ' (older than 12 hours: check the snapshot schedule)' : ''}. {s.backups!.length} kept.</p>
                <table>
                  <thead><tr><th>Taken</th><th>Where</th><th>Size</th></tr></thead>
                  <tbody>{s.backups!.slice(0, 6).map((b) => (
                    <tr key={b.Name}><td>{new Date(b.Time).toLocaleString()}</td><td><code>{b.Location}</code></td>
                      <td>{b.Error ? <span className="error">{b.Error}</span> : b.Size}</td></tr>))}
                  </tbody>
                </table>
              </>}
        </div>
      </section>
    </>
  );
}

type StorageSettings = { endpoint: string; bucket: string; accessKey: string; secret: boolean; public: string };

// Storage: the bucket chain snapshots go to (the chains' snapshot schedule), and new nodes and
// outsiders download them from.
function Storage() {
  const [s, setS] = useState<StorageSettings | null>(null);
  const [f, setF] = useState({ Endpoint: '', Bucket: '', AccessKey: '', Secret: '', Public: '' });
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const load = () => api.get<StorageSettings>('/api/settings/storage').then((x) => { setS(x); setF({ Endpoint: x.endpoint, Bucket: x.bucket, AccessKey: x.accessKey, Secret: '', Public: x.public }); });
  useEffect(() => { load(); }, []);
  if (!s) return null;
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const save = () => {
    setBusy(true); setMsg('');
    api.put('/api/settings/storage', f).then(() => { setMsg('Saved: the bucket works. The operator restarts to use it'); load(); })
      .catch((e) => setMsg(e.message)).finally(() => setBusy(false));
  };
  return (
    <section className="panel">
      <div className="phead"><h2>Snapshot storage</h2></div>
      <div className="pbody">
        <p className="muted">A bucket off these servers (Cloudflare R2, or any S3) for copies of the chain data, on each chain's schedule (daily for nira). New nodes start from them, and other operators download them from the public URL.</p>
        <div className="grid2">
          <label className="field">Endpoint<input value={f.Endpoint} onChange={set('Endpoint')} placeholder="<account id>.r2.cloudflarestorage.com" /></label>
          <label className="field">Bucket<input value={f.Bucket} onChange={set('Bucket')} placeholder="nira-snapshots" /></label>
          <label className="field">Access key ID<input value={f.AccessKey} onChange={set('AccessKey')} autoComplete="off" /></label>
          <label className="field">Secret access key<input type="password" value={f.Secret} onChange={set('Secret')} autoComplete="off"
            placeholder={s.secret ? 'Set (enter a new one to replace it)' : ''} /></label>
        </div>
        <label className="field">Public URL<input value={f.Public} onChange={set('Public')} placeholder="https://snapshots.example.com" />
          <span className="hint">The bucket's public address (R2: Settings, Public access, a custom domain or the r2.dev URL). Without it nodes cannot start from a stored snapshot.</span></label>
        <div className="row">
          <button className="btn primary" onClick={save} disabled={busy || !f.Endpoint || !f.Bucket}>{busy ? 'Checking the bucket…' : 'Save'}</button>
          {msg && <span className="note">{msg}</span>}
        </div>
      </div>
    </section>
  );
}

interface Edge { mode: string; port: number; ip: boolean; ipAddr: string; cloudflare: { connected: boolean; tunnel: string; zones: string[] | null; error: string } }

const modes = [
  { id: 'domain', name: 'Your domain', text: "DNS A records point at the edge server; HTTPS with Let's Encrypt. Needs a public IP and ports 80 and 443 open." },
  { id: 'cloudflare', name: 'Cloudflare Tunnel', text: "Everything reaches the cluster through Cloudflare. No open ports (only this dashboard on the IP while the switch below is on), no public IP needed; Cloudflare holds the certificates and the DNS records." },
  { id: 'test', name: 'Test names', text: 'Plain HTTP for names without DNS: <network>.localhost on this machine, <network>.<ip>.sslip.io on your LAN. No certificates.' },
];

// PublicAccess: how the networks' public names (RPC, explorer, faucet, this dashboard) reach
// the cluster. Changing it makes them all again.
export function PublicAccess() {
  const [e, setE] = useState<Edge | null>(null);
  const [mode, setMode] = useState('domain');
  const [port, setPort] = useState('80');
  const [token, setToken] = useState('');
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const load = () => api.get('/api/settings/edge').then((x: Edge) => { setE(x); setMode(x.mode); setPort(String(x.port || 80)); });
  useEffect(() => { load(); }, []);
  const run = async (f: () => Promise<unknown>, done: string) => {
    setBusy(true); setMsg('');
    try { await f(); setMsg(done); setToken(''); await load(); } catch (err) { setMsg((err as Error).message); }
    setBusy(false);
  };
  if (!e) return null;
  const cf = e.cloudflare;
  return (
    <section className="panel">
      <div className="phead"><h2>Public access</h2></div>
      <div className="pbody">
        <fieldset className="modes">
          <legend className="muted">How people reach your networks' RPC, explorers, faucets and this dashboard</legend>
          {modes.map((m) => (
            <label key={m.id} className={'mode' + (mode === m.id ? ' on' : '')}>
              <input type="radio" name="edge" value={m.id} checked={mode === m.id} onChange={() => setMode(m.id)} />
              <span><b>{m.name}</b>{e.mode === m.id && <span className="muted"> (in use)</span>}<br /><span className="muted">{m.text}</span></span>
            </label>))}
        </fieldset>
        {mode === 'test' && (
          <label className="field" style={{ maxWidth: 220 }}>Public HTTP port<input inputMode="numeric" value={port} onChange={(x) => setPort(x.target.value)} />
            <span className="hint">The port the edge answers on: 80, or the one you mapped</span></label>)}
        {mode === 'cloudflare' && (
          <div className="sub">
            {cf.connected
              ? <p><Status cls={cf.error ? 'warn' : 'ok'} text={cf.error ? 'Tunnel needs attention' : 'Connected'} /> Tunnel <code>{cf.tunnel}</code> for {cf.zones?.map((z) => <code key={z}>{z} </code>)}</p>
              : <ol className="steps">
                  <li>Set up Zero Trust once (any team name, Free plan): <a href="https://one.dash.cloudflare.com/" target="_blank" rel="noreferrer">one.dash.cloudflare.com</a></li>
                  <li>Make an API token: <a href="https://dash.cloudflare.com/profile/api-tokens" target="_blank" rel="noreferrer">dash.cloudflare.com/profile/api-tokens</a>, Create Token, Custom token, with these permissions:
                    <ul>
                      <li>Account · Cloudflare Tunnel · Edit</li>
                      <li>Zone · DNS · Edit</li>
                      <li>Zone · Zone · Read</li>
                    </ul>
                    Zone Resources: your domain. No IP filter.</li>
                  <li>Copy the token value (shown once) and paste it below.</li>
                </ol>}
            {cf.error && <p className="note warn">{cf.error}</p>}
            <div className="row">
              <input type="password" value={token} onChange={(x) => setToken(x.target.value)} placeholder={cf.connected ? 'New API token (optional)' : 'Cloudflare API token'} aria-label="Cloudflare API token" autoComplete="off" style={{ flex: '1 1 260px' }} />
              <button className="btn" disabled={busy || !token} onClick={() => run(() => api.put('/api/settings/edge/cloudflare', { Token: token }), 'Connected to Cloudflare')}>{cf.connected ? 'Replace token' : 'Connect'}</button>
              {cf.connected && e.mode !== 'cloudflare' && <button className="btn ghost" disabled={busy} onClick={() => run(() => api.del('/api/settings/edge/cloudflare'), 'Disconnected; the tunnel is deleted')}>Disconnect</button>}
            </div>
            <p className="note">Names are one level under your domain, so Cloudflare's free certificate covers them: network domain <code>testnet.example.org</code> gives <code>rpc-testnet.example.org</code>. Protect this dashboard with Cloudflare Access (Zero Trust, Access, Applications).</p>
          </div>)}
        {!ui.noLogin && <label className="check"><input type="checkbox" checked={e.ip} disabled={busy}
          onChange={(x) => run(() => api.put('/api/settings/edge/ip', { On: x.target.checked }), x.target.checked ? 'The dashboard answers on the IP again' : 'The dashboard is off the IP: use its address')} />
          Dashboard also on the server's IP{e.ipAddr && <> (<code>https://{e.ipAddr.split(', ')[0]}</code>)</>}: works even when names or Cloudflare do not. Only the dashboard: networks stay on their names.</label>}
        <div className="row">
          <button className="btn primary" disabled={busy || (mode === e.mode && (mode !== 'test' || Number(port) === (e.port || 80))) || (mode === 'cloudflare' && !cf.connected)}
            onClick={() => run(() => api.put('/api/settings/edge', { Mode: mode, Port: Number(port) || 0 }), 'Saved. Every public name is made again for it.')}>Use this</button>
          {busy && <span className="note">Working…</span>}
          {msg && <span className="note">{msg}</span>}
        </div>
      </div>
    </section>
  );
}
