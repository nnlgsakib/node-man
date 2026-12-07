import { useEffect, useState } from 'react';
import { api } from '../api';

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
      <section className="panel">
        <div className="phead"><h2>Dashboard address</h2></div>
        <div className="pbody">
          <p className="muted">A name for this dashboard, served on HTTPS with a Let's Encrypt certificate. Point its A record at your edge server first.</p>
          <div className="row">
            <input className="mono" value={host} onChange={(e) => setHost(e.target.value)} placeholder="dashboard.example.org" aria-label="Dashboard address" style={{ flex: '1 1 260px' }} />
            <button className="btn primary" disabled={!host} onClick={() => api.put('/api/settings/dashboard', { Host: host }).then(() => setHostMsg(`Saved. Open https://${host}`)).catch((e) => setHostMsg(e.message))}>Save</button>
            {hostMsg && <span className="note">{hostMsg}</span>}
          </div>
        </div>
      </section>
      <section className="panel">
        <div className="phead"><h2>Joining new servers</h2></div>
        <div className="pbody">
          <p className="muted">New servers join through your first server (the control plane). Both values come from it.</p>
          <label className="field">Cluster address<input className="mono" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://203.0.113.1:6443" />
            <span className="hint">Its public IP, port 6443</span></label>
          <label className="field">Join token<input type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder={hasToken ? 'Set (enter a new one to replace it)' : 'Not set'} autoComplete="off" />
            <span className="hint">On that server: <code>cat /var/lib/rancher/k3s/server/node-token</code></span></label>
          <div className="row">
            <button className="btn primary" onClick={() => api.put('/api/settings', { ServerURL: url, JoinToken: token })
              .then(() => { setMsg('Saved'); setToken(''); if (token) setHasToken(true); }).catch((e) => setMsg(e.message))}>Save</button>
            {msg && <span className="note">{msg}</span>}
          </div>
        </div>
      </section>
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
