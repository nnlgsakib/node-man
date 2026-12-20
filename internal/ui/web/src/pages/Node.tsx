import { Fragment, useEffect, useState } from 'react';
import { api, mode, type Network, type NodeInfo, type Server, type Transfer } from '../api';
import { Confirm, Copy, Dialog, Icon, Status, ago, bytes, phaseOf, usePoll, useReauth } from '../ui';
import { KeyExport } from './Chain';
import { Logs, MoveNode } from './Network';
import { NodeUsage } from './Resources';

interface NodeDetail {
  node: NodeInfo; yaml: string; spec: string; signer: boolean; join: boolean; keys: string[]; operatorKey: boolean; genesisOperator: boolean; relay: string;
  transfer: Transfer | null;
}
interface Join {
  operator?: string; keep?: boolean; removed?: boolean; auto?: boolean; tx?: { To: string; Value: string; Data: string }; hash?: string; error?: string;
  Synced: boolean; Height: string; Status: string; Balance: string; Need: string; Funded: boolean;
  Symbol: string; Receipt: string; Problem: string;
}

// coins: wei as the coin, up to 4 decimals.
const coins = (wei?: string) => {
  if (!wei) return '–';
  const w = BigInt(wei), whole = w / 10n ** 18n, frac = (w % 10n ** 18n).toString().padStart(18, '0').slice(0, 4).replace(/0+$/, '');
  return whole.toLocaleString() + (frac ? '.' + frac : '');
};

const steps: [Transfer['Phase'], string, string][] = [
  ['copy', 'Copy the data', 'it keeps running meanwhile'],
  ['final', 'Stop it, copy the last changes', 'every file is checked'],
  ['swap', 'Switch to the copy', 'its name and address in the cluster stay'],
  ['start', 'Start on the new server', 'then the old copy is deleted'],
];

// Moving: a node on its way to another server, step by step.
function Moving({ t, name, onCancel }: { t: Transfer; name: string; onCancel: () => Promise<unknown> }) {
  const [ask, setAsk] = useState(false);
  const at = steps.findIndex(([p]) => p === t.Phase);
  const { Done, Total, Pass } = t.Progress;
  const pct = Total ? Math.round((Done / Total) * 100) : 0;
  return (
    <div className="panel">
      <div className="phead"><h2>Moving from {t.From} to {t.To}</h2>
        {at < 2 && <button className="btn" onClick={() => setAsk(true)}>Stop the move</button>}</div>
      <div className="pbody">
        <ol className="moves" aria-live="polite">
          {steps.map(([p, what, note], i) => (
            <li key={p} className={i < at ? 'done' : i === at ? 'now' : ''} aria-current={i === at ? 'step' : undefined}>
              <b>{what}</b> <span className="muted">{note}</span>
              {i === at && i < 2 && Total > 0 && <>
                <div className="meter"><div className="bar" role="progressbar" aria-label={what} aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}><i style={{ width: pct + '%' }} /></div></div>
                <span className="note">{bytes(Done)} of {bytes(Total)}{Pass > 1 && `, round ${Pass}: what changed during the last one`}</span>
              </>}
            </li>))}
        </ol>
        {t.Error && <p className="error" role="alert">{t.Error}</p>}
      </div>
      {ask && (
        <Confirm title={`Stop moving ${name}`} action="Stop the move" onClose={() => setAsk(false)} onDo={onCancel}>
          <p>{name} stays on {t.From}{at === 1 && ' and starts again there'}. What was copied to {t.To} is deleted.</p>
        </Confirm>)}
    </div>
  );
}

// NodePage: one node: its state, a new validator's setup, its keys, data and spec.
export function NodePage({ ns, name, net, reload }: { ns: string; name: string; net: Network; reload: () => void }) {
  const d = usePoll<NodeDetail>(`/api/networks/${ns}/nodes/${name}`, 5000);
  const servers = usePoll<Server[]>('/api/servers', 30000);
  const [ask, setAsk] = useState<'' | 'restart' | 'hold' | 'delete' | 'keys' | 'logs' | 'move' | 'opkey' | 'rmop'>('');
  const [wipe, setWipe] = useState(false);
  if (d.error) return <p className="error">{d.error}</p>;
  if (!d.data) return <p className="muted">Loading…</p>;
  const n = d.data.node;
  const val = d.data.signer;
  const act = (a: string) => api.post(`/api/networks/${ns}/nodes/${name}/${a}`).then(d.reload);
  const fields = Object.entries(n.Fields ?? {}).sort(([a], [b]) => a.localeCompare(b));
  return (
    <>
      <div className="row">
        <a href={`#/n/${ns}/nodes`} className="btn ghost">All nodes</a>
        <h2 className="grow">{n.Name} <span className="muted">{n.Role} on <a href={`#/servers/${n.Host}`}>{n.Host}</a></span></h2>
        <Status {...phaseOf(n)} />
      </div>
      <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
        <button className="btn" onClick={() => setAsk('logs')}><Icon name="logs" />Logs</button>
        <button className="btn" onClick={() => setAsk('restart')}><Icon name="restart" />Restart</button>
        {n.Hold
          ? <button className="btn" onClick={() => act('unhold')}><Icon name="play" />Start again</button>
          : <button className="btn" onClick={() => setAsk('hold')}><Icon name="pause" />Stop for maintenance</button>}
        {n.Phase === 'Held' && !n.Hold && !n.Moving && <button className="btn" onClick={() => act('release')}><Icon name="unlock" />Release the safety stop</button>}
        {!n.Moving && <button className="btn" onClick={() => setAsk('move')}><Icon name="move" />{servers.data?.some((s) => s.Name === n.Host && !s.Ready) ? 'Move off the dead server' : 'Move to another server'}</button>}
        <button className="btn" onClick={() => setAsk('keys')}><Icon name="out" />Download keys</button>
        {d.data.genesisOperator && <button className="btn" onClick={() => setAsk('opkey')} title="The genesis validator's operator wallet (bond, rewards): one hex private key, to import into a wallet"><Icon name="out" />Operator key</button>}
        {d.data.genesisOperator && <button className="btn danger" onClick={() => setAsk('rmop')} title="After you saved the operator key in your own wallet: delete node-man's copy"><Icon name="trash" />Remove operator key</button>}
        {!val && <a className="btn" href={`/api/networks/${ns}/nodes/${name}/snapshot`} download><Icon name="out" />Download data</a>}
        <button className="btn danger" onClick={() => { setWipe(false); setAsk('delete'); }}><Icon name="trash" />Delete</button>
      </div>

      {d.data.transfer && <Moving t={d.data.transfer} name={name} onCancel={() => api.del(`/api/networks/${ns}/nodes/${name}/transfer`).then(d.reload)} />}

      {d.data.join && <Setup ns={ns} name={name} onKeys={() => setAsk('keys')} />}

      <NodeUsage ns={ns} name={name} />

      <div className="panel">
        <div className="phead"><h2>State</h2><span className="note">{n.Held || ago(n.Since)}</span></div>
        <div className="pbody">
          <dl className="kv">
            <dt>Image</dt><dd><code>{n.Image || '–'}</code>{n.Outdated && <span className="tag warn">waiting to restart</span>}{n.PendingUpgrade && <span className="tag warn">upgrade {n.PendingUpgrade}</span>}</dd>
            <dt>Restarts</dt><dd>{n.Restarts}</dd>
            <dt>Disk</dt><dd>{n.Storage || 'chain default'}{n.Fields?.dataBytes && `, ${(Number(n.Fields.dataBytes) / 1e9).toFixed(1)} GB used`}</dd>
            {d.data.relay && <><dt>Relay</dt><dd>p2p reachable through {d.data.relay}</dd></>}
            {(n.Alerts ?? []).length > 0 && <><dt>Alerts</dt><dd>{n.Alerts!.map((a) => <span key={a} className="tag bad">{a}</span>)}</dd></>}
            {fields.map(([k, v]) => <Fragment key={k}><dt>{k}</dt><dd><code>{v}</code></dd></Fragment>)}
          </dl>
        </div>
      </div>

      <Spec ns={ns} name={name} spec={d.data.spec} yaml={d.data.yaml} onSaved={d.reload} />

      {ask === 'logs' && <Logs ns={ns} node={name} onClose={() => setAsk('')} />}
      {ask === 'keys' && <KeyExport path={`/api/networks/${ns}/nodes/${name}/keys`} file={`${name}-keys.tar.gz`} onClose={() => setAsk('')} />}
      {ask === 'opkey' && <KeyExport path={`/api/networks/${ns}/keys?only=network-keys/${name}.operator.key`} file={`${ns}-${name}-operator.key`} onClose={() => setAsk('')} />}
      {ask === 'rmop' && <RemoveKey path={`/api/networks/${ns}/nodes/${name}/operator-key/remove`} operator={`${name}'s operator wallet`} onClose={() => { setAsk(''); d.reload(); }} />}
      {ask === 'move' && <MoveNode ns={ns} net={net} node={n} servers={servers.data ?? []} onClose={() => { setAsk(''); d.reload(); }} />}
      {ask === 'restart' && (
        <Confirm title={`Restart ${name}`} action="Restart" onClose={() => setAsk('')} onDo={() => act('restart')}>
          <p>The node software stops and starts again; it catches up in a few seconds.{val && ' A validator misses the blocks in between.'}</p>
        </Confirm>)}
      {ask === 'hold' && (
        <Confirm title={`Stop ${name} for maintenance`} action="Stop node" danger onClose={() => setAsk('')} onDo={() => act('hold')}>
          <p>The node software stays stopped until you start it again; its server and data stay.{val && ' This validator stops signing: stopping too many at once halts the chain.'}</p>
        </Confirm>)}
      {ask === 'delete' && (
        <Confirm title={`Delete ${name}`} action="Delete node" danger typed={name} onClose={() => setAsk('')}
          onDo={() => api.del(`/api/networks/${ns}/nodes/${name}${wipe ? '?wipe=1' : ''}`).then(() => { reload(); location.hash = `#/n/${ns}/nodes`; })}>
          <p>The node stops and is removed. Its keys are kept{d.data.operatorKey && ', and so is the operator key node-man keeps'}. Download them first if it ran as a validator.</p>
          <label className="check" style={{ marginTop: 12 }}><input type="checkbox" checked={wipe} onChange={(e) => setWipe(e.target.checked)} />Also delete its chain data on {n.Host}</label>
        </Confirm>)}
    </>
  );
}

// Setup: a new validator's way in: synced, operator key, bond, register, active; then the key
// leaves the cluster for a cold wallet (the explorer manages the validator from there).
function Setup({ ns, name, onKeys }: { ns: string; name: string; onKeys: () => void }) {
  const j = usePoll<Join>(`/api/networks/${ns}/nodes/${name}/join`, 5000);
  const info = usePoll<{ explorer?: string }>(`/api/networks/${ns}/info`, 600000).data;
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState('');
  const [key, setKey] = useState('');
  const [removing, setRemoving] = useState(false);
  const base = `/api/networks/${ns}/nodes/${name}/join`;
  const run = (what: string, f: () => Promise<unknown>) => async () => {
    setBusy(what); setErr('');
    try { await f(); j.reload(); } catch (e) { setErr((e as Error).message); }
    setBusy('');
  };
  if (!j.data) return j.error ? <p className="error">{j.error}</p> : null;
  const s = j.data;
  const sym = s.Symbol || 'coins';
  const done = !!s.Status;
  const hasOp = !!s.operator;
  const item = (ok: boolean, now: boolean, title: string, body: React.ReactNode) => (
    <li className={ok ? 'done' : now ? 'on' : ''}><b>{title}</b>{(now || ok) && <div>{body}</div>}</li>
  );
  const explorer = info?.explorer
    ? <a href={info.explorer} target="_blank" rel="noreferrer">the explorer's My validator page</a>
    : "the explorer's My validator page";
  return (
    <div className="panel">
      <div className="phead"><h2>Validator setup</h2><span className="note">{done ? `on the chain: ${s.Status}` : 'not a validator yet'}</span></div>
      <div className="pbody">
        <ol className="check-steps">
          {item(s.Synced, !s.Synced, 'Node synced', s.Synced ? `At height ${Number(s.Height).toLocaleString()}.` : `Catching up${s.Height ? `, at height ${Number(s.Height).toLocaleString()}` : ''}. Registering earlier gets it jailed.`)}
          {item(hasOp, !hasOp, 'Operator key', hasOp
            ? <span>{s.removed ? 'Moved to a cold wallet' : 'Kept by node-man'}: <code>{s.operator}</code></span>
            : <>
                <div className="row" style={{ gap: 8 }}>
                  <button className="btn" disabled={!!busy} onClick={run('Making the key (the first time pulls a tool image)…', () => api.put(base, { Keep: 'new', Auto: true }))}>Make a new key</button>
                </div>
                <div className="row" style={{ gap: 8 }}>
                  <input type="password" value={key} onChange={(e) => setKey(e.target.value)} placeholder="or paste an operator private key (hex)" autoComplete="off" />
                  <button className="btn" disabled={key.trim().length < 64 || !!busy} onClick={run('Keeping the key…', () => api.put(base, { Keep: 'import', Key: key, Auto: true }))}>Use this key</button>
                </div>
              </>)}
          {item(s.Funded || done || s.Receipt === 'ok', hasOp && !s.Funded && !done, 'Bond funded', done || s.Receipt === 'ok' ? `Sent with the register transaction (${coins(s.tx?.Value)} ${sym}).` : s.Need
            ? <><span>Balance {coins(s.Balance)} of {coins(s.Need)} {sym} needed (the bond {coins(s.tx?.Value)} plus fees).</span>
                {!s.Funded && <div className="row" style={{ gap: 8 }}>Send {coins((BigInt(s.Need) - BigInt(s.Balance || '0')).toString())} {sym} to <code>{s.operator}</code><Copy text={s.operator!} /></div>}</>
            : 'Waiting for the node to build the register transaction.')}
          {item(done || s.Receipt === 'ok', s.Funded && !done, 'Register', <>
            {s.Receipt === 'pending' && <p>Transaction <code>{s.hash}</code> waits for a block.</p>}
            {s.Receipt === 'ok' && !done && <p>Transaction <code>{s.hash}</code> is in. The node shows as registered in a moment.</p>}
            {s.Receipt === 'failed' && <p className="error">Transaction <code>{s.hash}</code> failed on the chain.</p>}
            {s.Problem && !done && <p className="error">{s.Problem}</p>}
            {s.error && <p className="error">{s.error}</p>}
            {!done && s.Receipt !== 'pending' && s.Receipt !== 'ok' && s.keep && (
              <div className="row" style={{ gap: 8 }}>
                <button className="btn primary" disabled={!s.Synced || !s.Funded || !!s.Problem || !!busy} onClick={run('Sending…', () => api.post(base + '/send'))}>Send the bond now</button>
                <label className="check"><input type="checkbox" checked={!!s.auto} onChange={(e) => run('Saving…', () => api.put(base, { Auto: e.target.checked }))()} />Send by itself once synced and funded (checked every 30 s)</label>
              </div>)}
          </>)}
          {item(s.Status === 'active', done, 'Active', <span>Status <b>{s.Status}</b>.{s.Status === 'pending' && ' It joins the validators at the next epoch.'}</span>)}
          {item(!!s.removed, done && !!s.keep, 'Operator key to a cold wallet', s.removed
            ? <span>Not in the cluster any more. Rewards, duty key, unjail and exit: import the key into your wallet and use {explorer}.</span>
            : <>
                <span>The key holds the bond and the rewards: keep it out of the cluster from now on. Download the node's keys (the file has <code>operator.key</code>), import it into a cold or hardware wallet, then remove it here.</span>
                <div className="row" style={{ gap: 8 }}>
                  <button className="btn" onClick={onKeys}><Icon name="out" />Download keys</button>
                  <button className="btn danger" onClick={() => setRemoving(true)}>Remove the key from the cluster</button>
                </div>
              </>)}
        </ol>
        {busy && <p className="muted">{busy}</p>}
        {err && <p className="error">{err}</p>}
      </div>
      {removing && <RemoveKey path={base + '/remove-key'} operator={s.operator!} onClose={() => { setRemoving(false); j.reload(); }} />}
    </div>
  );
}

function RemoveKey({ path, operator, onClose }: { path: string; operator: string; onClose: () => void }) {
  const re = useReauth();
  const [saved, setSaved] = useState(false);
  const [err, setErr] = useState('');
  const go = async () => {
    setErr('');
    try { await api.post(path, re.body); onClose(); } catch (e) { setErr((e as Error).message); }
  };
  return (
    <Dialog title="Remove the operator key" onClose={onClose} footer={<>
      <button className="btn ghost" onClick={onClose}>Cancel</button>
      <button className="btn danger" disabled={!saved || !re.ready} onClick={go}>Remove the key</button>
    </>}>
      <p>node-man deletes its only copy of the key for <code>{operator}</code>. Without your own copy the bond and the rewards are lost for good.</p>
      <label className="check"><input type="checkbox" checked={saved} onChange={(e) => setSaved(e.target.checked)} />I downloaded the keys and imported <code>operator.key</code> into my wallet</label>
      {re.fields}
      {err && <p className="error">{err}</p>}
    </Dialog>
  );
}

// Spec: the node's settings as YAML (the operator applies them), and the whole resource.
function Spec({ ns, name, spec, yaml, onSaved }: { ns: string; name: string; spec: string; yaml: string; onSaved: () => void }) {
  const [text, setText] = useState(spec);
  const [edited, setEdited] = useState(false);
  const [err, setErr] = useState('');
  useEffect(() => { if (!edited) setText(spec); }, [spec, edited]);
  const save = async () => {
    setErr('');
    try { await api.put(`/api/networks/${ns}/nodes/${name}/spec`, { YAML: text }); setEdited(false); onSaved(); }
    catch (e) { setErr((e as Error).message); }
  };
  return (
    <div className="panel">
      <div className="phead"><h2>Settings (spec)</h2><span className="note">Chain, role and server stay; the node restarts with changes</span></div>
      <div className="pbody">
        <textarea className="code" rows={Math.min(24, text.split('\n').length + 1)} value={text} spellCheck={false}
          onChange={(e) => { setText(e.target.value); setEdited(true); }} aria-label="Node spec YAML" />
        <div className="row" style={{ gap: 8 }}>
          <button className="btn primary" disabled={!edited} onClick={save}>Save</button>
          {edited && <button className="btn ghost" onClick={() => { setText(spec); setEdited(false); }}>Undo</button>}
        </div>
        {err && <p className="error">{err}</p>}
        <details><summary>Whole resource, with status</summary><pre className="code">{yaml}</pre></details>
      </div>
    </div>
  );
}
