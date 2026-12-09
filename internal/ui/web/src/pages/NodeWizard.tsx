import { useState } from 'react';
import { api, type Network, type Server, type Snapshot } from '../api';
import { Dialog, bytes, spread, usePoll } from '../ui';

// What each role is for, as the wizard explains it (a kind's other roles get a plain line).
const about: Record<string, string> = {
  validator: 'Signs blocks and votes. Needs the bond in an operator wallet and keys that never run twice.',
  rpc: 'Serves the public endpoints (JSON-RPC, WebSocket, REST, CometBFT) and state sync for outsiders.',
  full: 'Keeps the chain and serves blocks to other nodes. Make it a bootstrap node so other operators can join.',
  archive: 'Keeps all history (big disk). Feeds the explorer; runs debug APIs, so never public.',
  seed: 'Hands out peer addresses only. Outsiders cannot sync from it.',
};

type Wallet = 'new' | 'import';
const steps = ['Role', 'Server', 'Setup', 'Review'];

// NodeWizard: a node in steps: role, server, what that role needs, review. A new validator then
// continues on its node page (sync, bond, register).
export function NodeWizard({ ns, net, bootstrap, onClose, onMade }: {
  ns: string; net: Network; bootstrap?: boolean; onClose: () => void; onMade: (name: string) => void;
}) {
  const servers = usePoll<Server[]>('/api/servers', 60000);
  const info = usePoll<{ publicP2P: boolean; import: string[]; joinSteps: boolean; spread: boolean }>(`/api/networks/${ns}/info`, 600000).data;
  const stored = usePoll<Snapshot | null>(`/api/networks/${ns}/snapshot`, 60000).data;
  const next = (r: string) => { let i = 0; while (net.nodes.some((n) => n.Name === r + i)) i++; return r + i; };
  const first = bootstrap && net.roles.includes('full') ? 'full' : '';
  const [step, setStep] = useState(first ? 1 : 0);
  const [role, setRole] = useState(first);
  const [name, setName] = useState(first ? next(first) : '');
  const [host, setHost] = useState('');
  const [storage, setStorage] = useState('');
  const [from, setFrom] = useState('');
  const [pub, setPub] = useState(!!bootstrap);
  const [via, setVia] = useState('');
  const [moved, setMoved] = useState(false); // validator: keys of one already registered
  const [keys, setKeys] = useState<Record<string, string>>({});
  const [wallet, setWallet] = useState<Wallet>('new');
  const [key, setKey] = useState('');
  const [auto, setAuto] = useState(true);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState('');
  const val = role === 'validator';
  const pick = (r: string) => { setRole(r); setName(next(r)); setPub(false); setMoved(r === 'validator' && !info?.joinSteps); };
  const ready = (servers.data ?? []).filter((s) => s.Ready && !s.Cordoned);
  const vhosts = net.nodes.filter((n) => n.Role === 'validator').map((n) => n.Host);
  const sources = net.nodes.filter((n) => n.Role !== 'validator' && n.Phase === 'Running');
  const serves = (net.chain.endpoints ?? []).filter((e) => e.role === role);
  const load = async (f: string, file?: File) => {
    const k = { ...keys };
    if (file) k[f] = await file.text(); else delete k[f];
    setKeys(k);
  };
  const can = [
    !!role,
    !!host,
    !!name && (!val || (moved ? 'priv_validator_key.json' in keys : wallet !== 'import' || key.trim().length >= 64)),
    true,
  ];
  const go = async () => {
    setErr('');
    try {
      setBusy('Making the node…');
      await api.post(`/api/networks/${ns}/nodes`, { Name: name, Role: role, Host: host, Storage: storage, BootstrapFrom: val ? '' : from,
        PublicP2P: pub, RelayVia: pub ? via : '', Keys: val && moved ? keys : {} });
      if (val && !moved) {
        setBusy('Setting up the operator key (the first time pulls a tool image)…');
        await api.put(`/api/networks/${ns}/nodes/${name}/join`, { Keep: wallet, Key: key, Auto: auto })
          .catch((e) => alert(`The node is made; set its operator key on its page: ${(e as Error).message}`));
      }
      onMade(name);
    } catch (e) { setErr((e as Error).message); setBusy(''); }
  };
  const footer = <>
    <button className="btn ghost" onClick={step ? () => setStep(step - 1) : onClose} disabled={!!busy}>{step ? 'Back' : 'Cancel'}</button>
    {step < 3
      ? <button className="btn primary" disabled={!can[step]} onClick={() => setStep(step + 1)}>Next</button>
      : <button className="btn primary" disabled={!!busy} onClick={go}>{busy || 'Create node'}</button>}
  </>;
  return (
    <Dialog title={bootstrap ? 'Add bootstrap node' : 'Add node'} onClose={onClose} footer={footer} wide>
      <ol className="wsteps" aria-label="Steps">
        {steps.map((s, i) => <li key={s} className={i === step ? 'on' : i < step ? 'done' : ''}>{s}</li>)}
      </ol>

      {step === 0 && (
        <fieldset className="modes"><legend>What should this node do?</legend>
          {net.roles.map((r) => (
            <label key={r} className={'mode' + (role === r ? ' on' : '')}>
              <input type="radio" name="role" checked={role === r} onChange={() => pick(r)} />
              <span><b>{r}</b><br /><span className="muted">{about[r] ?? `A ${r} node.`}</span></span>
            </label>
          ))}
        </fieldset>
      )}

      {step === 1 && (
        <fieldset className="modes"><legend>Which server runs it?</legend>
          {ready.map((s) => {
            const why = val ? spread([...vhosts, s.Name]) : '';
            const refused = !!why && !!info?.spread;
            return (
              <label key={s.Name} className={'mode' + (host === s.Name ? ' on' : '')}>
                <input type="radio" name="host" checked={host === s.Name} onChange={() => setHost(s.Name)} disabled={refused} />
                <span><b>{s.Name}</b> <span className="muted">{s.PublicIP ? `public ${s.PublicIP}` : `${s.IP}, no public IP`}</span><br />
                  <span className="muted">{s.Nodes?.length ?? 0} nodes, CPU {Math.round((s.CPUUsed / s.CPU) * 100) || 0}%, memory {bytes(s.MemUsed)} of {bytes(s.Mem)}, disk {bytes(s.Disk - s.DiskUsed)} free</span>
                  {why && <><br /><span className="warn-text">{why}{refused ? ' Refused on this network: add a server first.' : ' Allowed on a devnet.'}</span></>}</span>
              </label>
            );
          })}
          {!ready.length && <p className="muted">No server ready. Add one under Servers.</p>}
        </fieldset>
      )}

      {step === 2 && <>
        <div className="grid2">
          <label className="field">Name<input value={name} onChange={(e) => setName(e.target.value)} /></label>
          <label className="field">Disk size<input value={storage} onChange={(e) => setStorage(e.target.value)} placeholder={role === 'archive' ? '500Gi (role default)' : 'chain default'} />
            <span className="hint">e.g. 200Gi. Grows only by moving the node later; leave room.</span></label>
        </div>

        {val && <>
          <fieldset className="modes"><legend>Keys</legend>
            <label className={'mode' + (!moved ? ' on' : '')}><input type="radio" checked={!moved} onChange={() => setMoved(false)} disabled={!info?.joinSteps} />
              <span><b>New validator</b><br /><span className="muted">The node makes new keys. Then it syncs, its operator key sends the bond, and it joins the validators.{!info?.joinSteps && ' This chain kind has no join steps.'}</span></span></label>
            <label className={'mode' + (moved ? ' on' : '')}><input type="radio" checked={moved} onChange={() => setMoved(true)} />
              <span><b>Move a registered validator here</b><br /><span className="muted">Import its key files. Stop the old node first and keep it stopped: two copies of one validator get it slashed.</span></span></label>
          </fieldset>
          {moved && (
            <div className="grid2">
              {(info?.import ?? []).map((f) => (
                <label key={f} className="field"><code>{f}</code>
                  <input type="file" accept=".json,application/json" onChange={(e) => load(f, e.target.files?.[0])} /></label>
              ))}
            </div>
          )}
          {!moved && <>
            <fieldset className="modes"><legend>Operator key: holds the bond and the rewards</legend>
              <label className={'mode' + (wallet === 'new' ? ' on' : '')}><input type="radio" checked={wallet === 'new'} onChange={() => setWallet('new')} />
                <span><b>A new key</b><br /><span className="muted">node-man makes it; you send the bond to its address.</span></span></label>
              <label className={'mode' + (wallet === 'import' ? ' on' : '')}><input type="radio" checked={wallet === 'import'} onChange={() => setWallet('import')} />
                <span><b>My key</b><br /><span className="muted">An operator key you have (a funded one, say), pasted here.</span></span></label>
            </fieldset>
            {wallet === 'import' && <label className="field">Private key (hex)<input type="password" value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" /></label>}
            <p className="note">The key stays in the cluster (a Secret) only until the validator is on the chain: then download it from the node's page, remove it from the cluster and manage the validator (rewards, exit) from a cold wallet in the explorer.</p>
            <label className="check"><input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} />Register by itself once the node is synced and the bond is there</label>
          </>}
        </>}

        {!val && (
          <label className="field">Start from
            <select value={from} onChange={(e) => setFrom(e.target.value)}>
              <option value="">Sync from the first block</option>
              {stored?.url && <option value="stored">The stored snapshot, height {stored.height} (checksum checked)</option>}
              {sources.map((n) => <option key={n.Name} value={n.Name}>A copy of {n.Name}'s data (faster)</option>)}
            </select>
            <span className="hint">The copied node pauses for a moment while its data is copied.</span>
          </label>
        )}
        {serves.length > 0 && <p className="note">Serves {serves.map((e) => e.host).join(', ')} with the other {role} nodes.</p>}
        {role === 'archive' && <p className="note">Never behind a public endpoint: it runs debug APIs.</p>}
        {!val && info?.publicP2P && <>
          <label className="check"><input type="checkbox" checked={pub} onChange={(e) => setPub(e.target.checked)} />
            Bootstrap node: reachable from the internet, for other operators' nodes</label>
          {pub && (
            <label className="field">Reachable at
              <select value={via} onChange={(e) => setVia(e.target.value)}>
                <option value="">The public IP of its own server (p2p port 26656)</option>
                {(servers.data ?? []).filter((s) => s.Ready && s.Name !== host).map((s) => <option key={s.Name} value={s.Name}>A relay on {s.Name} ({s.PublicIP || s.IP}), the next free port from 26656</option>)}
              </select>
              <span className="hint">Relay: for a server behind NAT, or one already running a bootstrap node.</span>
            </label>)}
        </>}
      </>}

      {step === 3 && (
        <dl className="kv">
          <dt>Role</dt><dd>{role}{pub && ', bootstrap'}</dd>
          <dt>Name</dt><dd>{name}</dd>
          <dt>Server</dt><dd>{host}{pub && via && `, reachable through a relay on ${via}`}</dd>
          <dt>Disk</dt><dd>{storage || 'chain default'}</dd>
          {!val && <><dt>Start</dt><dd>{from === 'stored' ? 'stored snapshot' : from ? `copy of ${from}` : 'first block'}</dd></>}
          {val && <><dt>Keys</dt><dd>{moved ? `imported: ${Object.keys(keys).join(', ')}` : 'new, made by the node'}</dd></>}
          {val && !moved && <><dt>Operator</dt><dd>{wallet === 'new' ? 'a new key' : 'your key'}{auto && ', registers by itself'}</dd></>}
        </dl>
      )}
      {step === 3 && val && !moved && <p className="note">Next, on the node's page: it syncs, you send the bond to the operator key, then it registers and becomes active at the next epoch.</p>}
      {err && <p className="error">{err}</p>}
    </Dialog>
  );
}
