import { useState, type FormEvent } from 'react';
import { api } from '../api';
import { Icon } from '../ui';

// Gate: the first-time setup (setup token from the pod's log, a password, an authenticator app),
// then the login (password and the app's 6-digit code).
export function Gate({ setup, onIn }: { setup: boolean; onIn: () => void }) {
  const [token, setToken] = useState('');
  const [password, setPassword] = useState('');
  const [password2, setPassword2] = useState('');
  const [code, setCode] = useState('');
  const [qr, setQr] = useState<{ secret: string; qr: string } | null>(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);

  const run = (f: () => Promise<unknown>) => async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true); setErr('');
    try { await f(); } catch (x) { setErr((x as Error).message); }
    setBusy(false);
  };

  const head = (
    <div className="row" style={{ gap: 12 }}>
      <span style={{ color: 'var(--action)' }}><Icon name="mark" size={28} /></span>
      <div>
        <h1>node-man</h1>
        <p className="muted">{setup ? 'Create the admin account' : 'Log in to your fleet'}</p>
      </div>
    </div>
  );

  if (setup && !qr) {
    return (
      <div className="gate">
        <form className="card panel" onSubmit={run(async () => {
          if (password !== password2) throw new Error('The passwords differ');
          setQr(await api.post('/api/setup', { token, password }));
        })}>
          {head}
          <label className="field">Setup token
            <input value={token} onChange={(e) => setToken(e.target.value)} autoComplete="off" required />
            <span className="hint">Printed once by the dashboard: <code>kubectl -n node-man logs deploy/node-man-ui</code></span>
          </label>
          <label className="field">Password
            <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} minLength={12} autoComplete="new-password" required />
            <span className="hint">At least 12 characters</span>
          </label>
          <label className="field">Password again
            <input type="password" value={password2} onChange={(e) => setPassword2(e.target.value)} autoComplete="new-password" required />
          </label>
          {err && <p className="error">{err}</p>}
          <button className="btn primary" disabled={busy}>Continue</button>
        </form>
      </div>
    );
  }
  if (setup && qr) {
    return (
      <div className="gate">
        <form className="card panel" onSubmit={run(async () => { await api.post('/api/setup/confirm', { token, code }); onIn(); })}>
          {head}
          <p>Scan this with an authenticator app (Google Authenticator, Aegis, 1Password), then enter the code it shows.</p>
          <div className="qr"><img src={qr.qr} alt="Authenticator QR code" /></div>
          <p className="note">Or enter the key by hand: <code style={{ wordBreak: 'break-all' }}>{qr.secret}</code></p>
          <label className="field">6-digit code
            <input inputMode="numeric" pattern="[0-9]{6}" value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} autoComplete="one-time-code" required />
          <span className="hint">You stay signed in on this browser for 30 days</span>
          </label>
          {err && <p className="error">{err}</p>}
          <button className="btn primary" disabled={busy}>Create account</button>
        </form>
      </div>
    );
  }
  return (
    <div className="gate">
      <form className="card panel" onSubmit={run(async () => { await api.post('/api/login', { password, code }); onIn(); })}>
        {head}
        <label className="field">Password
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" required autoFocus />
        </label>
        <label className="field">Authenticator code
          <input inputMode="numeric" pattern="[0-9]{6}" value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} autoComplete="one-time-code" required />
          <span className="hint">You stay signed in on this browser for 30 days</span>
        </label>
        {err && <p className="error">{err}</p>}
        <button className="btn primary" disabled={busy}>{busy ? 'Checking…' : 'Log in'}</button>
      </form>
    </div>
  );
}
