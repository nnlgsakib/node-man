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
  const [vals, setVals] = useState<string[]>([]);
  const [extra, setExtra] = useState<{ Role: string; Host: string }[]>([]);
  const [log, setLog] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const k = kinds.data?.find((x) => x.Name === kind) ?? kinds.data?.[0];
  const ready = (servers.data ?? []).filter((s) => s.Ready && !s.Cordoned);

  useEffect(() => { if (k && !kind) setKind(k.Name); }, [k, kind]);
  useEffect(() => { if (k) setChainId(k.Profiles[profile] ?? ''); }, [k, profile]);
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
      const last = await api.stream('POST', '/api/networks', { Name: name, Kind: k!.Name, Profile: profile, ChainID: chainId, Admin: admin, Validators: vals, Extra: extra }, setLog);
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
            <label className="field">Admin address (optional)<input className="mono" value={admin} onChange={(e) => setAdmin(e.target.value)} placeholder="0x…" />
              <span className="hint">Empty: a new admin key, kept in the network's Secrets</span></label>
          </div>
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
          {spread(vals) && <p className={profile === 'devnet' ? 'note' : 'error'}>{spread(vals)}{profile === 'devnet' ? ' Allowed on a devnet.' : ''}</p>}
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
        <button className="btn primary" disabled={busy || !name || !k || !vals.length} onClick={go}>Create network</button>
        <a className="btn ghost" href="#/">Cancel</a>
      </div>
    </div>
  );
}
