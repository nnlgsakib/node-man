import { useEffect, useState } from 'react';
import { api, type Kind, type Server } from '../api';
import { Icon, StreamLog, spread, usePoll } from '../ui';

const profileText: Record<string, string> = {
  devnet: 'For development: fast blocks, short epochs, a small committee.',
  testnet: 'Public test network with production settings.',
  mainnet: 'The real network. Give it your own admin address and a chain ID of your own.',
};

// NewNetwork: a chain kind and profile, the genesis validators (one per server picked), and the
// other nodes. The genesis and keys are made in the cluster and stay there.
export function NewNetwork({ onMade }: { onMade: () => void }) {
  const kinds = usePoll<Kind[]>('/api/kinds', 600000);
  const servers = usePoll<Server[]>('/api/servers', 30000);
  const [kind, setKind] = useState('');
  const [profile, setProfile] = useState('testnet');
  const [name, setName] = useState('testnet');
  const [chainId, setChainId] = useState('');
  const [admin, setAdmin] = useState('');
  const [force, setForce] = useState(false); // validators on few servers, on purpose
  const [mine, setMine] = useState(false); // admin wallet: mine (an address given) or a new one node-man keeps
  const [vals, setVals] = useState<string[]>([]);
  const [extra, setExtra] = useState<{ Role: string; Host: string }[]>([]);
  const [log, setLog] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const k = kinds.data?.find((x) => x.Name === kind) ?? kinds.data?.[0];
  const ready = (servers.data ?? []).filter((s) => s.Ready && !s.Cordoned);

  useEffect(() => { if (k && !kind) setKind(k.Name); }, [k, kind]);
  useEffect(() => { if (k) setChainId(k.Profiles[profile] ?? ''); }, [k, profile]);
  useEffect(() => setMine(profile === 'mainnet'), [profile]);
  const adminOk = !mine || /^0x[0-9a-fA-F]{40}$/.test(admin);
  const eth = (window as { ethereum?: { request: (a: { method: string }) => Promise<string[]> } }).ethereum;
  const fromWallet = async () => {
    try { setAdmin((await eth!.request({ method: 'eth_requestAccounts' }))[0] ?? ''); }
    catch (e) { setErr((e as Error).message); }
  };
  useEffect(() => {
    if (ready.length && !vals.length) {
      const hosts = ready.map((s) => s.Name);
      setVals([0, 1, 2, 3].map((i) => hosts[i % hosts.length]));
      setExtra([{ Role: 'rpc', Host: hosts[1 % hosts.length] }, { Role: 'archive', Host: hosts[0] }]);
    }
  }, [servers.data]); // eslint-disable-line

  const go = async () => {
    setBusy(true); setErr(''); setLog('');
    try {
      const last = await api.stream('POST', '/api/networks', { Name: name, Kind: k!.Name, Profile: profile, ChainID: chainId, Admin: mine ? admin : '', Validators: vals, Extra: extra, Force: force }, setLog);
      if (last === 'done') onMade();
    } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };
  const done = log.trim().endsWith('done');
  const hostSel = (v: string, on: (h: string) => void, label: string) => (
    <select value={v} onChange={(e) => on(e.target.value)} aria-label={label}>
      {ready.map((s) => <option key={s.Name}>{s.Name}</option>)}
    </select>
  );

  if (log) {
    return (
      <div className="page">
        <div className="head"><div><h1>Creating {name}</h1><p className="sub">The genesis and validator keys are made inside the cluster and stored as Secrets there.</p></div></div>
        <StreamLog text={log} />
        {err && <p className="error">{err}</p>}
        {done && <div className="row"><a className="btn primary" href={`#/n/${name}`}>Open {name}</a></div>}
      </div>
    );
  }
  return (
    <div className="page" style={{ maxWidth: 880 }}>
      <div className="head"><div><h1>New network</h1><p className="sub">A chain of its own: genesis, validators, RPC and archive nodes. Add the explorer and public endpoints after.</p></div></div>
      <section className="panel">
        <div className="phead"><h2>Chain</h2></div>
        <div className="pbody">
          <div className="grid2">
            <label className="field">Profile
              <select value={profile} onChange={(e) => { setProfile(e.target.value); setName(e.target.value); }}>
                {Object.keys(k?.Profiles ?? {}).sort().map((p) => <option key={p}>{p}</option>)}
              </select>
              <span className="hint">{profileText[profile]}</span>
            </label>
            <label className="field">Name<input value={name} onChange={(e) => setName(e.target.value)} />
              <span className="hint">Also its namespace; lowercase letters, digits, dashes</span></label>
            <label className="field">Chain ID<input className="mono" value={chainId} onChange={(e) => setChainId(e.target.value)} placeholder="nira_9988992-1" />
              <span className="hint">The number in it is the EVM chain ID wallets see</span></label>
          </div>
          <fieldset className="modes"><legend>Admin wallet{k?.AdminNote && <span className="muted">: {k.AdminNote}</span>}</legend>
            <label className={'mode' + (!mine ? ' on' : '')}><input type="radio" checked={!mine} onChange={() => setMine(false)} />
              <span><b>Create one</b><br /><span className="muted">node-man makes a new admin key and keeps it in the network's Secrets. Download it after (Chain tab: Export, Download admin wallet) and import it in a wallet.</span></span></label>
            <label className={'mode' + (mine ? ' on' : '')}><input type="radio" checked={mine} onChange={() => setMine(true)} />
              <span><b>My wallet</b><br /><span className="muted">Paste its address. Only the address: its key never comes here.</span></span></label>
          </fieldset>
          {mine && (
            <div className="row">
              <label className="field grow">Admin address<input className="mono" value={admin} onChange={(e) => setAdmin(e.target.value.trim())} placeholder="0x…" /></label>
              {eth && <button className="btn" onClick={fromWallet}><Icon name="unlock" />From browser wallet</button>}
            </div>
          )}
          {mine && admin && !adminOk && <p className="error">An address: 0x and 40 hex digits.</p>}
          {kinds.data && kinds.data.length > 1 && (
            <label className="field">Chain software<select value={kind} onChange={(e) => setKind(e.target.value)}>{kinds.data.map((x) => <option key={x.Name}>{x.Name}</option>)}</select></label>
          )}
        </div>
      </section>
      <section className="panel">
        <div className="phead"><h2>Genesis validators</h2><span className="note">Spread them over servers: a server down then stops only some of them</span></div>
        <div className="pbody">
          {vals.map((v, i) => (
            <div key={i} className="row">
              <span style={{ width: 60 }}>val{i}</span>
              <div className="grow">{hostSel(v, (h) => setVals(vals.map((x, j) => (j === i ? h : x))), `Server of val${i}`)}</div>
              <button className="btn icon ghost" aria-label={`Remove val${i}`} disabled={vals.length <= 1} onClick={() => setVals(vals.filter((_, j) => j !== i))}><Icon name="x" /></button>
            </div>
          ))}
          <div className="row">
            <button className="btn" onClick={() => setVals([...vals, ready[vals.length % ready.length]?.Name ?? ''])}><Icon name="plus" />Add validator</button>
            <span className="note">{vals.length} validators: the chain keeps going with up to {Math.floor((vals.length - 1) / 3)} of them down.</span>
          </div>
          {spread(vals) && <p className={profile === 'devnet' || force ? 'note' : 'error'}>{spread(vals)}{profile === 'devnet' ? ' Allowed on a devnet.' : ''}</p>}
          {spread(vals) && profile !== 'devnet' && <label className="check"><input type="checkbox" checked={force} onChange={(e) => setForce(e.target.checked)} />Create anyway: I know one server down can stop this chain (add servers and move validators later)</label>}
        </div>
      </section>
      <section className="panel">
        <div className="phead"><h2>Other nodes</h2></div>
        <div className="pbody">
          {extra.map((x, i) => (
            <div key={i} className="row">
              <div style={{ width: 160 }}>
                <select value={x.Role} onChange={(e) => setExtra(extra.map((y, j) => (j === i ? { ...y, Role: e.target.value } : y)))} aria-label="Role">
                  {(k?.Roles ?? []).filter((r) => r !== 'validator').map((r) => <option key={r}>{r}</option>)}
                </select>
              </div>
              <div className="grow">{hostSel(x.Host, (h) => setExtra(extra.map((y, j) => (j === i ? { ...y, Host: h } : y))), 'Server')}</div>
              <button className="btn icon ghost" aria-label="Remove node" onClick={() => setExtra(extra.filter((_, j) => j !== i))}><Icon name="x" /></button>
            </div>
          ))}
          <div className="row"><button className="btn" onClick={() => setExtra([...extra, { Role: 'rpc', Host: ready[0]?.Name ?? '' }])}><Icon name="plus" />Add node</button>
            <span className="note">RPC nodes serve wallets and apps; the explorer needs an archive node.</span></div>
        </div>
      </section>
      {err && <p className="error">{err}</p>}
      <div className="row">
        <button className="btn primary" disabled={busy || !name || !k || !vals.length || !adminOk || (!!spread(vals) && profile !== 'devnet' && !force)} onClick={go}>Create network</button>
        <a className="btn ghost" href="#/">Cancel</a>
      </div>
    </div>
  );
}
