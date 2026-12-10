import { useState } from 'react';
import { api } from '../api';
import { Confirm, Copy, Icon, Status, usePoll } from '../ui';

// The faucet: test coins for anyone, on its own address. It pays from its own key: fund it by
// sending coins to the address shown.

interface FaucetInfo {
  deployed: boolean; available?: boolean; ready?: boolean; url?: string; account?: string; balance?: number; adminWallet?: boolean;
  values?: { Host: string; Amount: number; Minutes: number; Symbol: string; CaptchaSite: string };
}

export function Faucet({ ns, domain }: { ns: string; domain: string }) {
  const f = usePoll<FaucetInfo>(`/api/networks/${ns}/faucet`, 15000);
  const d = f.data;
  const v = d?.values;
  const [form, setForm] = useState<{ Host: string; Amount: string; Minutes: string; CaptchaSite: string; CaptchaSecret: string; Wallet: string; Key: string } | null>(null);
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const [ask, setAsk] = useState(false);
  if (!d || (!d.deployed && !d.available)) return null;
  const edit = () => setForm({ Host: v?.Host ?? (domain ? `faucet.${domain}` : ''), Amount: String(v?.Amount ?? 1), Minutes: String(v?.Minutes ?? 1440), CaptchaSite: v?.CaptchaSite ?? '', CaptchaSecret: '', Wallet: 'new', Key: '' });
  const save = async () => {
    if (!form) return;
    setBusy(true); setMsg('');
    try {
      await api.put(`/api/networks/${ns}/faucet`, { ...form, Amount: Number(form.Amount), Minutes: Number(form.Minutes) });
      setForm(null); f.reload();
    } catch (e) { setMsg((e as Error).message); }
    setBusy(false);
  };
  const set = (k: keyof NonNullable<typeof form>) => (e: { target: { value: string } }) => setForm({ ...form!, [k]: e.target.value });
  const low = d.balance !== undefined && v && d.balance < v.Amount * 10;
  return (
    <section className="panel">
      <div className="phead"><h2>Faucet</h2>
        {d.deployed && <Status cls={d.ready ? 'ok' : 'warn'} text={d.ready ? 'Running' : 'Starting'} />}
        <span className="grow" />
        {!form && <button className={'btn ' + (d.deployed ? '' : 'primary')} onClick={edit}>{d.deployed ? 'Change' : <><Icon name="plus" />Set up faucet</>}</button>}
        {d.deployed && !form && <button className="btn ghost" onClick={() => setAsk(true)}>Remove</button>}
      </div>
      <div className="pbody">
        {!d.deployed && !form && <p className="muted">A page where anyone gets test coins for their wallet, once a day per address and per IP.</p>}
        {d.deployed && !form && v && <>
          <div className="facts">
            <span>Address <a href={d.url} target="_blank" rel="noreferrer"><code>{d.url}</code></a></span>
            <span>Pays <b>{v.Amount} {v.Symbol}</b> every {v.Minutes >= 60 ? `${v.Minutes / 60} h` : `${v.Minutes} min`}</span>
            <span>Captcha <b>{v.CaptchaSite ? 'hCaptcha' : 'off'}</b></span>
          </div>
          {d.account
            ? <p className={low ? 'error' : 'muted'}>Pays from <code>{d.account}</code> <Copy text={d.account} />, holding <b>{d.balance?.toLocaleString() ?? '?'} {v.Symbol}</b>.{low ? ' Running low: send it more coins.' : ' Send coins to this address to fund it.'}</p>
            : <p className="note">Its account shows once it runs.</p>}
          {!v.CaptchaSite && <p className="note">Without a captcha, scripts can drain it with many addresses and IPs. Add an hCaptcha site key for a public testnet.</p>}
        </>}
        {form && <>
          <div className="grid2">
            <label className="field">Address<input value={form.Host} onChange={set('Host')} placeholder="faucet.testnet.example.org" />
              <span className="hint">A DNS A record for it, pointing at the edge server</span></label>
            <label className="field">Coins per request<input type="number" min="0" step="any" value={form.Amount} onChange={set('Amount')} /></label>
            <label className="field">Wait between requests (minutes)<input type="number" min="1" value={form.Minutes} onChange={set('Minutes')} />
              <span className="hint">Per address and per IP</span></label>
            <label className="field">hCaptcha site key<input value={form.CaptchaSite} onChange={set('CaptchaSite')} placeholder="Optional" /></label>
            <label className="field">hCaptcha secret<input type="password" value={form.CaptchaSecret} onChange={set('CaptchaSecret')} autoComplete="off" placeholder={v?.CaptchaSite ? 'Set (enter a new one to replace it)' : 'Optional'} />
              <span className="hint">Free at hcaptcha.com</span></label>
          </div>
          <fieldset className="modes"><legend>Pays from</legend>
            <label className={'mode' + (form.Wallet === 'new' ? ' on' : '')}><input type="radio" checked={form.Wallet === 'new'} onChange={() => setForm({ ...form, Wallet: 'new' })} />
              <span><b>{d.deployed ? 'Its current key' : 'A new key'}</b><br /><span className="muted">{d.deployed ? 'No change.' : 'node-man makes one; send coins to its address after.'}</span></span></label>
            <label className={'mode' + (form.Wallet === 'key' ? ' on' : '')}><input type="radio" checked={form.Wallet === 'key'} onChange={() => setForm({ ...form, Wallet: 'key' })} />
              <span><b>My funded key</b><br /><span className="muted">A private key that holds coins already, pasted here.</span></span></label>
            {d.adminWallet && <label className={'mode' + (form.Wallet === 'admin' ? ' on' : '')}><input type="radio" checked={form.Wallet === 'admin'} onChange={() => setForm({ ...form, Wallet: 'admin' })} />
              <span><b>The admin wallet</b><br /><span className="muted">The network's admin key, kept here since the network was made.</span></span></label>}
          </fieldset>
          {form.Wallet === 'key' && <label className="field">Private key (hex)<input type="password" value={form.Key} onChange={set('Key')} autoComplete="off" /></label>}
          {form.Wallet === 'admin' && <p className="error">The faucet then holds the whole admin balance in a public service: a flaw in it, or in its server, can lose all of it. Safer: a new key, and send it only what it should give out.</p>}
          {d.deployed && form.Wallet !== 'new' && <p className="note">The old key stays only in your exports: move its remaining coins first if you need them.</p>}
          <div className="row">
            <button className="btn primary" disabled={busy || !form.Host || (form.Wallet === 'key' && !/^(0x)?[0-9a-fA-F]{64}$/.test(form.Key.trim()))} onClick={save}>{d.deployed ? 'Save' : 'Set up faucet'}</button>
            <button className="btn ghost" onClick={() => { setForm(null); setMsg(''); }}>Cancel</button>
            {msg && <span className="error">{msg}</span>}
          </div>
        </>}
      </div>
      {ask && <Confirm title="Remove the faucet" action="Remove" danger onClose={() => setAsk(false)}
        onDo={() => api.del(`/api/networks/${ns}/faucet`).then(f.reload)}>
        <p>Its page goes away. Its key and coins stay: setting it up again pays from the same account.</p>
      </Confirm>}
    </section>
  );
}
