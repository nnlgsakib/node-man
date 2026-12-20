import { useEffect, useRef, useState } from 'react';
import { api, type Endpoint, type Network, type NodeInfo, type Server, type Snapshot, type Upgrade } from '../api';
import { Confirm, Dialog, Icon, Status, StreamLog, ago, bytes, phaseOf, usePoll } from '../ui';
import { Chain } from './Chain';
import { Publish } from './Publish';
import { NodePage } from './Node';
import { NodeWizard } from './NodeWizard';
import { Usage } from './Resources';

const tabs = [['nodes', 'Nodes'], ['chain', 'Chain'], ['explorer', 'Explorer'], ['resources', 'Resources'], ['endpoints', 'Public endpoints'], ['software', 'Software'], ['events', 'Events'], ['manage', 'Manage']];

export function NetworkPage({ ns, tab, node, onGone }: { ns: string; tab: string; node?: string; onGone: () => void }) {
  const net = usePoll<Network>(`/api/networks/${ns}`, 5000);
  const n = net.data;
  const [boot, setBoot] = useState(false);
  return (
    <div className="page">
      <div className="head">
        <div>
          <h1>{ns}</h1>
          <p className="sub">{n ? <><code>{n.summary.ChainID}</code>, {n.summary.Kind}, height {n.summary.Height.toLocaleString()}, {n.summary.Running} of {n.summary.Nodes} nodes running</> : 'Loading…'}</p>
        </div>
      </div>
      {net.error && <p className="error">{net.error}</p>}
      <nav className="tabs" aria-label="Network">
        {tabs.map(([k, l]) => <a key={k} href={`#/n/${ns}/${k}`} className={tab === k || (k === 'nodes' && tab === 'node') ? 'on' : ''}>{l}</a>)}
      </nav>
      {n && tab === 'nodes' && <Nodes ns={ns} net={n} reload={net.reload} />}
      {n && tab === 'chain' && <Chain ns={ns} net={n} onBootstrap={() => setBoot(true)} />}
      {n && boot && <NodeWizard ns={ns} net={n} bootstrap onClose={() => setBoot(false)} onMade={(x) => { setBoot(false); net.reload(); location.hash = `#/n/${ns}/node/${x}`; }} />}
      {n && tab === 'node' && node && <NodePage ns={ns} name={node} net={n} reload={net.reload} />}
      {n && tab === 'explorer' && <Explorer ns={ns} net={n} />}
      {n && tab === 'resources' && <Usage network={ns} />}
      {n && tab === 'endpoints' && <Endpoints ns={ns} net={n} reload={net.reload} />}
      {n && tab === 'software' && <Software ns={ns} net={n} reload={net.reload} />}
      {n && tab === 'events' && <Events net={n} />}
      {n && tab === 'manage' && <Manage ns={ns} onGone={onGone} />}
    </div>
  );
}

function Nodes({ ns, net, reload }: { ns: string; net: Network; reload: () => void }) {
  const [adding, setAdding] = useState(false);
  const [logs, setLogs] = useState<string | null>(null);
  const [ask, setAsk] = useState<{ node: NodeInfo; what: 'hold' | 'restart' | 'delete' } | null>(null);
  const servers = usePoll<Server[]>('/api/servers', 30000);
  const down = (h: string) => servers.data?.some((s) => s.Name === h && !s.Ready) ?? false;
  const [moving, setMoving] = useState<NodeInfo | null>(null);
  const [wipe, setWipe] = useState(false);
  const act = (name: string, a: string) => api.post(`/api/networks/${ns}/nodes/${name}/${a}`).then(reload);
  return (
    <>
      <div className="row">
        <p className="muted grow">Validators sign blocks; RPC nodes serve the public endpoints; an archive node keeps all history for the explorer.</p>
        <button className="btn primary" onClick={() => setAdding(true)}><Icon name="plus" />Add node</button>
      </div>
      <div className="panel tbl">
        <table>
          <thead><tr><th>Node</th><th>Role</th><th>Server</th><th>State</th><th className="num">Height</th><th className="num">Peers</th><th className="num">Data</th><th>Notes</th><th className="num">Actions</th></tr></thead>
          <tbody>
            {net.nodes.map((n) => (
              <tr key={n.Name}>
                <td><a href={`#/n/${ns}/node/${n.Name}`}><b>{n.Name}</b></a></td>
                <td>{n.Role}</td>
                <td><a href={`#/servers/${n.Host}`}>{n.Host}</a>{down(n.Host) && <span className="tag bad">server down</span>}</td>
                <td><Status {...phaseOf(n)} /><div className="note">{n.Held || ago(n.Since)}</div></td>
                <td className="num">{n.Height ? Number(n.Height).toLocaleString() : '–'}</td>
                <td className="num">{n.Peers || '–'}</td>
                <td className="num">{n.Fields?.dataBytes ? `${(Number(n.Fields.dataBytes) / 1e9).toFixed(1)} GB` : '–'}</td>
                <td>
                  <div className="row" style={{ gap: 6 }}>
                    {n.ValidatorStatus && <span className="tag">{n.ValidatorStatus}</span>}
                    {n.Role === 'validator' && !n.ValidatorStatus && <a className="tag warn" href={`#/n/${ns}/node/${n.Name}`}>setup not finished</a>}
                    {n.Moving && <a className="tag warn" href={`#/n/${ns}/node/${n.Name}`}>moving to {n.Moving}</a>}
                    {n.Outdated && <span className="tag warn">waiting to restart</span>}
                    {n.PendingUpgrade && <span className="tag warn">upgrade {n.PendingUpgrade}</span>}
                    {(n.Alerts ?? []).map((a) => <span key={a} className="tag bad">{a}</span>)}
                  </div>
                </td>
                <td className="actions">
                  {!n.Moving && <button className="btn icon ghost" title="Move to another server" aria-label={`Move ${n.Name} to another server`} onClick={() => setMoving(n)}><Icon name="move" /></button>}
                  <button className="btn icon ghost" title="Logs" aria-label={`Logs of ${n.Name}`} onClick={() => setLogs(n.Name)}><Icon name="logs" /></button>
                  <button className="btn icon ghost" title="Restart" aria-label={`Restart ${n.Name}`} onClick={() => setAsk({ node: n, what: 'restart' })}><Icon name="restart" /></button>
                  {n.Hold
                    ? <button className="btn icon ghost" title="Start again" aria-label={`Start ${n.Name} again`} onClick={() => act(n.Name, 'unhold')}><Icon name="play" /></button>
                    : <button className="btn icon ghost" title="Stop for maintenance" aria-label={`Stop ${n.Name} for maintenance`} onClick={() => setAsk({ node: n, what: 'hold' })}><Icon name="pause" /></button>}
                  {n.Phase === 'Held' && !n.Hold && !n.Moving && <button className="btn icon ghost" title="Release the safety stop" aria-label={`Release ${n.Name}`} onClick={() => act(n.Name, 'release')}><Icon name="unlock" /></button>}
                  <button className="btn icon ghost" title="Delete" aria-label={`Delete ${n.Name}`} onClick={() => { setWipe(false); setAsk({ node: n, what: 'delete' }); }}><Icon name="trash" /></button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {net.nodes.length === 0 && <div className="empty">No nodes yet.</div>}
      </div>
      {adding && <NodeWizard ns={ns} net={net} onClose={() => setAdding(false)} onMade={(x) => { setAdding(false); reload(); location.hash = `#/n/${ns}/node/${x}`; }} />}
      {moving && <MoveNode ns={ns} net={net} node={moving} servers={servers.data ?? []} onClose={() => { setMoving(null); reload(); }} />}
      {logs && <Logs ns={ns} node={logs} onClose={() => setLogs(null)} />}
      {ask?.what === 'restart' && (
        <Confirm title={`Restart ${ask.node.Name}`} action="Restart" onClose={() => setAsk(null)} onDo={() => act(ask.node.Name, 'restart')}>
          <p>The node software stops and starts again; it catches up in a few seconds.{ask.node.Role === 'validator' && ' A validator misses the blocks in between.'}</p>
        </Confirm>
      )}
      {ask?.what === 'hold' && (
        <Confirm title={`Stop ${ask.node.Name} for maintenance`} action="Stop node" danger onClose={() => setAsk(null)} onDo={() => act(ask.node.Name, 'hold')}>
          <p>The node software stays stopped until you start it again; its server and data stay.{ask.node.Role === 'validator' && ' This validator stops signing: stopping too many at once halts the chain.'}</p>
        </Confirm>
      )}
      {ask?.what === 'delete' && (
        <Confirm title={`Delete ${ask.node.Name}`} action="Delete node" danger typed={ask.node.Name} onClose={() => setAsk(null)}
          onDo={() => api.del(`/api/networks/${ns}/nodes/${ask.node.Name}${wipe ? '?wipe=1' : ''}`).then(reload)}>
          <p>The node stops and is removed. Its keys are kept.</p>
          <label className="check" style={{ marginTop: 12 }}><input type="checkbox" checked={wipe} onChange={(e) => setWipe(e.target.checked)} />Also delete its chain data on {ask.node.Host}</label>
        </Confirm>
      )}
    </>
  );
}

export function Logs({ ns, node, onClose }: { ns: string; node: string; onClose: () => void }) {
  const [text, setText] = useState('');
  const [follow, setFollow] = useState(true);
  const stop = useRef<AbortController | null>(null);
  useEffect(() => {
    const ac = new AbortController();
    stop.current = ac;
    api.stream('GET', `/api/networks/${ns}/nodes/${node}/logs?tail=400${follow ? '&follow=1' : ''}`, undefined,
      (t) => setText(t.length > 400000 ? t.slice(-300000) : t), ac.signal).catch(() => {});
    return () => ac.abort();
  }, [ns, node, follow]);
  return (
    <Dialog title={`Logs of ${node}`} onClose={onClose} wide footer={
      <label className="check"><input type="checkbox" checked={follow} onChange={(e) => setFollow(e.target.checked)} />Follow new lines</label>}>
      <StreamLog text={text || 'Waiting for output…'} />
    </Dialog>
  );
}

function Explorer({ ns, net }: { ns: string; net: Network }) {
  const ex = usePoll<any>(`/api/networks/${ns}/explorer`, 8000);
  const servers = usePoll<Server[]>('/api/servers', 60000);
  const v = ex.data?.values ?? {};
  const [f, setF] = useState<any>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [ask, setAsk] = useState(false);
  const [wipe, setWipe] = useState(false);
  const [pausing, setPausing] = useState(false);
  const archive = net.nodes.find((n) => n.Role === 'archive');
  useEffect(() => {
    if (ex.data && !f) setF({ Host: v.Host || '', Port: v.Port || '', Server: v.Server || archive?.Host || '', Version: v.Version || '0.1.2',
      Title: v.Title || ns, Testnet: v.Testnet ?? !/main/.test(ns), CertResolver: ex.data.deployed ? (v.CertResolver || '') : 'letsencrypt',
      BackendImage: v.BackendImage || '', FrontendImage: v.FrontendImage || '', BackendEnv: envText(v.BackendEnv), FrontendEnv: envText(v.FrontendEnv) });
  }, [ex.data]); // eslint-disable-line
  if (!ex.data || !f) return <p className="muted">Loading…</p>;
  const save = async () => {
    setBusy(true); setErr('');
    try { await api.put(`/api/networks/${ns}/explorer`, { ...f, BackendEnv: envMap(f.BackendEnv), FrontendEnv: envMap(f.FrontendEnv) }); ex.reload(); } catch (e) { setErr((e as Error).message); }
    setBusy(false);
  };
  const set = (k: string) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const st = ex.data.stats ?? {};
  const paused = !!v.Paused;
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      {ex.data.deployed && (
        <section className="panel">
          <div className="phead">
            <h2>Explorer</h2>
            <div className="row">
              {!paused && <a className="btn" href={ex.data.url} target="_blank" rel="noreferrer"><Icon name="link" />Open</a>}
              {!paused && <button className="btn" onClick={() => api.post(`/api/networks/${ns}/explorer/restart`).then(ex.reload)}><Icon name="restart" />Restart</button>}
              <button className="btn" disabled={pausing} onClick={() => { setPausing(true); api.post(`/api/networks/${ns}/explorer/pause`, { On: !paused }).then(ex.reload).catch((e) => setErr(e.message)).finally(() => setPausing(false)); }}>
                <Icon name={paused ? 'play' : 'pause'} />{paused ? 'Resume' : 'Pause'}
              </button>
              <button className="btn danger" onClick={() => { setWipe(false); setAsk(true); }}><Icon name="trash" />Remove</button>
            </div>
          </div>
          <div className="pbody">
            {paused ? (
              <p className="muted">Paused: nothing of the explorer runs and its address is offline. Its database and settings are kept; Resume carries on indexing where it stopped.</p>
            ) : (
              <div className="facts">
                <span><b>{st.blocks ?? '–'}</b> blocks indexed</span>
                <span><b>{st.transactions ?? '–'}</b> transactions</span>
                <span>{st.finished ? 'Caught up' : st.indexedBlocks ? `Indexing, ${Math.round(Number(st.indexedBlocks) * 100)}%` : 'Starting'}</span>
                <a href={ex.data.url} target="_blank" rel="noreferrer" className="mono">{ex.data.url}</a>
              </div>
            )}
            <div className="row">{(ex.data.parts ?? []).map((p: any) => (
              <span key={p.Name} className="row" style={{ gap: 2 }} title={p.Image}>
                <Status cls={paused ? (p.Ready ? 'warn' : 'held') : p.Ready >= p.Wanted ? 'ok' : 'warn'}
                  text={`${p.Name.replace('explorer-', '')} ${paused ? (p.Ready ? 'stopping' : 'paused') : `${p.Ready}/${p.Wanted}`}`} />
                {!paused && p.Name !== 'explorer-db' && <button className="btn icon ghost" aria-label={`Restart ${p.Name}`} title={`Restart ${p.Name} (${p.Image})`}
                  onClick={() => api.post(`/api/networks/${ns}/explorer/restart?part=${p.Name}`).then(ex.reload)}><Icon name="restart" /></button>}
              </span>))}
            </div>
          </div>
        </section>
      )}
      <section className="panel">
        <div className="phead"><h2>{ex.data.deployed ? 'Settings' : 'Deploy an explorer'}</h2></div>
        <div className="pbody">
          {!archive && <p className="error">The explorer reads an archive node. Add a node with role archive first (Nodes tab).</p>}
          <div className="grid2">
            <label className="field">Address<input value={f.Host} onChange={set('Host')} placeholder="explorer.example.org" />
              <span className="hint">Point its DNS A record at your edge server</span></label>
            <label className="field">Server<select value={f.Server} onChange={set('Server')}>
              {(servers.data ?? []).map((s) => <option key={s.Name}>{s.Name}</option>)}</select>
              <span className="hint">Runs the database and the explorer; best near the archive node</span></label>
            <label className="field">Title<input value={f.Title} onChange={set('Title')} /></label>
            <label className="field">Version<input value={f.Version} onChange={set('Version')} />
              <span className="hint">nira-explorer release{ex.data.latest ? <>, newest <b>{ex.data.latest}</b>{f.Version !== ex.data.latest && <> <button type="button" className="btn ghost" onClick={() => setF({ ...f, Version: ex.data.latest })}>Use {ex.data.latest}</button></>}</> : ', e.g. 0.1.3'}. Save to update: backend and frontend restart on it, the chain is not touched</span></label>
            <label className="field">HTTPS port<input value={f.Port} onChange={set('Port')} placeholder="443" /></label>
            <label className="field">Certificate<select value={f.CertResolver} onChange={set('CertResolver')}>
              <option value="letsencrypt">Let's Encrypt</option><option value="">Built-in (testing)</option></select></label>
          </div>
          <label className="check"><input type="checkbox" checked={f.Testnet} onChange={(e) => setF({ ...f, Testnet: e.target.checked })} />Mark it as a test network</label>
          <details className="sub">
            <summary>Images and environment (advanced)</summary>
            <div className="grid2">
              <label className="field">Backend image<input className="mono" value={f.BackendImage} onChange={set('BackendImage')} placeholder={`ghcr.io/nnlgsakib/nira-blockscout:${f.Version}`} />
                <span className="hint">Empty: the release above. A whole name for another build or registry</span></label>
              <label className="field">Frontend image<input className="mono" value={f.FrontendImage} onChange={set('FrontendImage')} placeholder={`ghcr.io/nnlgsakib/nira-blockscout-frontend:${f.Version}`} /></label>
              <label className="field">Backend environment<textarea className="mono" rows={5} value={f.BackendEnv} onChange={set('BackendEnv')} placeholder={'COIN_NAME=NIRA\nINDEXER_DISABLE_PENDING_TRANSACTIONS_FETCHER=true'} />
                <span className="hint">NAME=value per line: added, or replacing the built-in one. NAME= removes a built-in one</span></label>
              <label className="field">Frontend environment<textarea className="mono" rows={5} value={f.FrontendEnv} onChange={set('FrontendEnv')} placeholder={'NEXT_PUBLIC_COLOR_THEME_DEFAULT=light'} />
                <span className="hint">Stored in plain text: no passwords or API secrets</span></label>
            </div>
            {(ex.data.parts ?? []).filter((p: any) => p.Env).map((p: any) => {
              const mine = Object.keys(envMap(p.Name === 'explorer-backend' ? f.BackendEnv : p.Name === 'explorer-frontend' ? f.FrontendEnv : ''));
              return (
                <details key={p.Name} className="sub">
                  <summary>{p.Name.replace('explorer-', '')} runs with {p.Env.length} variables</summary>
                  <pre className="mono" style={{ whiteSpace: 'pre-wrap', fontSize: 12 }}>{p.Env.map((e: string) => (mine.includes(e.split('=')[0]) ? '* ' : '  ') + e).join('\n')}</pre>
                  <span className="hint">* set by you above. The rest are built in and stay unless you replace them</span>
                </details>);
            })}
          </details>
          {err && <p className="error">{err}</p>}
          <div className="row"><button className="btn primary" disabled={busy || !archive || !f.Host} onClick={save}>{busy ? 'Applying…' : ex.data.deployed ? 'Save and update' : 'Deploy explorer'}</button></div>
        </div>
      </section>
      {ask && (
        <Confirm title="Remove the explorer" action="Remove explorer" danger onClose={() => setAsk(false)}
          onDo={() => api.del(`/api/networks/${ns}/explorer${wipe ? '?wipe=1' : ''}`).then(() => { setF(null); ex.reload(); })}>
          <p>The explorer stops and its address goes offline. The chain is not affected.</p>
          <label className="check" style={{ marginTop: 12 }}><input type="checkbox" checked={wipe} onChange={(e) => setWipe(e.target.checked)} />Also delete its database (indexing starts over)</label>
        </Confirm>
      )}
    </div>
  );
}

const portsHint: Record<string, string> = { evm: 'EVM JSON-RPC', 'evm-ws': 'EVM WebSocket', rpc: 'CometBFT RPC', rest: 'REST API' };

function Endpoints({ ns, net, reload }: { ns: string; net: Network; reload: () => void }) {
  return (
    <>
      <Publish ns={ns} onSaved={reload} />
      <ByHand key={JSON.stringify(net.chain.endpoints ?? [])} ns={ns} net={net} reload={reload} />
    </>
  );
}

// ByHand: every address, edited one by one (the panel above makes the usual set)
function ByHand({ ns, net, reload }: { ns: string; net: Network; reload: () => void }) {
  const mode = usePoll<{ mode: string }>('/api/settings/edge', 600000).data?.mode ?? 'domain';
  const ann = net.chain.ingress?.annotations ?? {};
  const [rows, setRows] = useState<Endpoint[]>(net.chain.endpoints ?? []);
  const [tls, setTls] = useState(ann['traefik.ingress.kubernetes.io/router.tls.certresolver'] === 'letsencrypt' || !net.chain.ingress);
  const [limit, setLimit] = useState(!!ann['traefik.ingress.kubernetes.io/router.middlewares'] || !net.chain.ingress);
  const [msg, setMsg] = useState('');
  const save = async () => {
    const a: Record<string, string> = { 'traefik.ingress.kubernetes.io/router.entrypoints': mode === 'test' ? 'web' : 'websecure' };
    if (tls && mode === 'domain') a['traefik.ingress.kubernetes.io/router.tls.certresolver'] = 'letsencrypt';
    if (limit) a['traefik.ingress.kubernetes.io/router.middlewares'] = `${ns}-ratelimit@kubernetescrd`;
    try { await api.put(`/api/networks/${ns}/chain`, { Endpoints: rows.filter((r) => r.host), Ingress: { annotations: a } }); setMsg('Saved'); reload(); }
    catch (e) { setMsg((e as Error).message); }
  };
  const edit = (i: number, k: keyof Endpoint, v: string) => setRows(rows.map((r, j) => (j === i ? { ...r, [k]: v } : r)));
  return (
    <details className="panel">
      <summary className="phead"><h2>Addresses by hand</h2><span className="note">Each address is served by every running node of its role</span></summary>
      <div className="pbody">
        <table>
          <thead><tr><th>Name</th><th>Address</th><th>Served by</th><th>Port</th><th /></tr></thead>
          <tbody>{rows.map((r, i) => (
            <tr key={i}>
              <td><input value={r.name} onChange={(e) => edit(i, 'name', e.target.value)} aria-label="Name" /></td>
              <td><input value={r.host} onChange={(e) => edit(i, 'host', e.target.value)} placeholder="rpc.example.org" aria-label="Address" /></td>
              <td><select value={r.role} onChange={(e) => edit(i, 'role', e.target.value)} aria-label="Role">{net.roles.map((x) => <option key={x}>{x}</option>)}</select></td>
              <td><select value={r.port} onChange={(e) => edit(i, 'port', e.target.value)} aria-label="Port">
                {Object.entries(portsHint).map(([p, h]) => <option key={p} value={p}>{h}</option>)}</select></td>
              <td className="actions"><button className="btn icon ghost" aria-label="Remove" onClick={() => setRows(rows.filter((_, j) => j !== i))}><Icon name="x" /></button></td>
            </tr>))}
          </tbody>
        </table>
        <div className="row"><button className="btn" onClick={() => setRows([...rows, { name: 'rpc' + (rows.length || ''), host: '', role: 'rpc', port: 'evm' }])}><Icon name="plus" />Add endpoint</button></div>
        {mode === 'domain' && <label className="check"><input type="checkbox" checked={tls} onChange={(e) => setTls(e.target.checked)} />HTTPS certificates from Let's Encrypt (needs real DNS names)</label>}
        <label className="check"><input type="checkbox" checked={limit} onChange={(e) => setLimit(e.target.checked)} />Rate limit: 20 requests a second per client, bursts of 50</label>
        {mode === 'domain' && <p className="note">DNS: an A record for each address, pointing at your edge server.</p>}
        <div className="row"><button className="btn primary" onClick={save}>Save endpoints</button>{msg && <span className="note">{msg}</span>}</div>
      </div>
    </details>
  );
}

function Software({ ns, net, reload }: { ns: string; net: Network; reload: () => void }) {
  const [image, setImage] = useState(net.chain.image);
  const ups = net.chain.upgrades ?? [];
  const [u, setU] = useState<Upgrade>({ name: '', image: '', mode: 'at-height', height: 0 });
  const [msg, setMsg] = useState('');
  const [ask, setAsk] = useState(false);
  const put = (b: object) => api.put(`/api/networks/${ns}/chain`, b).then(() => { setMsg('Saved'); reload(); }).catch((e) => setMsg(e.message));
  const waiting = net.nodes.filter((n) => n.Outdated || n.PendingUpgrade).length;
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <section className="panel">
        <div className="phead"><h2>Node software</h2><span className="note">{waiting ? `${waiting} nodes waiting to restart` : 'Every node is up to date'}</span></div>
        <div className="pbody">
          <label className="field">Image<input className="mono" value={image} onChange={(e) => setImage(e.target.value)} />
            <span className="hint">Changing it restarts the nodes one at a time (validators last, each only while the others are healthy). For a release that keeps consensus.</span></label>
          <div className="row"><button className="btn primary" disabled={image === net.chain.image} onClick={() => setAsk(true)}>Roll out</button>{msg && <span className="note">{msg}</span>}</div>
        </div>
      </section>
      <section className="panel">
        <div className="phead"><h2>Upgrades at a block height</h2><span className="note">For a release that changes consensus</span></div>
        <div className="pbody">
          {ups.length > 0 && (
            <table>
              <thead><tr><th>Name</th><th>Image</th><th>When</th><th /></tr></thead>
              <tbody>{ups.map((x, i) => (
                <tr key={i}><td>{x.name}</td><td className="mono">{x.image}</td><td>{x.mode === 'rolling' ? 'now, one node at a time' : `at height ${x.height?.toLocaleString()}`}</td>
                  <td className="actions"><button className="btn icon ghost" aria-label={`Remove ${x.name}`} onClick={() => put({ Upgrades: ups.filter((_, j) => j !== i) })}><Icon name="x" /></button></td></tr>))}
              </tbody>
            </table>
          )}
          <div className="grid3">
            <label className="field">Name<input value={u.name} onChange={(e) => setU({ ...u, name: e.target.value })} placeholder="v2" /></label>
            <label className="field">Image<input className="mono" value={u.image} onChange={(e) => setU({ ...u, image: e.target.value })} placeholder="ghcr.io/…/nirad:2.0.0" /></label>
            <label className="field">Switch at height<input inputMode="numeric" value={u.height || ''} onChange={(e) => setU({ ...u, height: Number(e.target.value) })} />
              <span className="hint">The last block the old version makes (upgrade plan height minus 1)</span></label>
          </div>
          <div className="row"><button className="btn" disabled={!u.name || !u.image || !u.height} onClick={() => put({ Upgrades: [...ups, u] })}><Icon name="plus" />Schedule upgrade</button></div>
        </div>
      </section>
      {ask && (
        <Confirm title="Roll out new node software" action="Roll out" onClose={() => setAsk(false)} onDo={() => put({ Image: image })}>
          <p>Every node of {ns} moves to <code>{image}</code>, one at a time. A node that is down pauses the rollout; stop it for maintenance to let it go on.</p>
        </Confirm>
      )}
    </div>
  );
}

function Events({ net }: { net: Network }) {
  return (
    <div className="panel tbl">
      <table>
        <thead><tr><th>When</th><th>Object</th><th>What</th><th>Details</th></tr></thead>
        <tbody>{net.events.map((e, i) => (
          <tr key={i}><td className="muted" style={{ whiteSpace: 'nowrap' }}>{ago(e.Time)}</td><td>{e.Object}</td>
            <td>{e.Type === 'Warning' ? <span className="tag warn">{e.Reason}</span> : e.Reason}</td><td>{e.Message}</td></tr>))}
        </tbody>
      </table>
      {net.events.length === 0 && <div className="empty">Nothing happened recently.</div>}
    </div>
  );
}

function Manage({ ns, onGone }: { ns: string; onGone: () => void }) {
  const [ask, setAsk] = useState(false);
  return (
    <section className="panel">
      <div className="phead"><h2>Delete this network</h2></div>
      <div className="pbody">
        <p>Removes every node, the keys, all chain data and the explorer of {ns}. This cannot be undone.</p>
        <div className="row"><button className="btn danger" onClick={() => setAsk(true)}><Icon name="trash" />Delete network</button></div>
      </div>
      {ask && (
        <Confirm title={`Delete ${ns}`} action="Delete network" danger typed={ns} onClose={() => setAsk(false)}
          onDo={async () => { await api.del(`/api/networks/${ns}?confirm=${ns}`); onGone(); location.hash = '#/'; }}>
          <p>Every node, key and block of {ns} is deleted. Keys you did not copy elsewhere are gone for good.</p>
        </Confirm>
      )}
    </section>
  );
}

// MoveNode: a node to another server: with its data while its server runs, else off the dead one.
export function MoveNode(p: { ns: string; net: Network; node: NodeInfo; servers: Server[]; onClose: () => void }) {
  return p.servers.some((s) => s.Name === p.node.Host && !s.Ready) ? <MoveOff {...p} /> : <TransferNode {...p} />;
}

// TransferNode: to another running server, data and keys along.
function TransferNode({ ns, net, node, servers, onClose }: { ns: string; net: Network; node: NodeInfo; servers: Server[]; onClose: () => void }) {
  const val = node.Role === 'validator';
  const [host, setHost] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const size = Number(node.Fields?.dataBytes ?? 0);
  const to = servers.filter((s) => s.Ready && !s.Cordoned && s.Name !== node.Host);
  const few = net.nodes.filter((n) => n.Role === 'validator').length < 4;
  const go = async () => {
    setBusy(true); setErr('');
    try { await api.post(`/api/networks/${ns}/nodes/${node.Name}/transfer`, { Host: host }); onClose(); location.hash = `#/n/${ns}/node/${node.Name}`; }
    catch (e) { setErr((e as Error).message); setBusy(false); }
  };
  return (
    <Dialog title={`Move ${node.Name} to another server`} onClose={onClose} footer={<>
      <button className="btn ghost" onClick={onClose}>Cancel</button>
      <button className="btn primary" onClick={go} disabled={busy || !host}>Move node</button>
    </>}>
      <p>{node.Name} moves with everything it has: chain data{size > 0 && ` (${bytes(size)})`}, keys and settings. It keeps running on {node.Host} while the data is copied, then stops for the last changes, usually under a minute.</p>
      <label className="field">New server
        <select value={host} onChange={(e) => setHost(e.target.value)}>
          <option value="">Choose a server</option>
          {to.map((s) => <option key={s.Name} value={s.Name}>{s.Name} ({s.Nodes?.length ?? 0} nodes, {bytes(Math.max(0, s.Disk - s.DiskUsed))} free)</option>)}
        </select>
      </label>
      {to.length === 0 && <p className="note">No other server is up and takes nodes: add one under Servers.</p>}
      {val && <p className="note">{few
        ? 'With fewer than 4 validators the chain stands still while this one is stopped, then goes on.'
        : 'It misses the blocks made while it is stopped. It cannot sign twice: it is fully stopped here before it starts there, and its signing record moves along.'}</p>}
      {err && <p className="error" role="alert">{err}</p>}
    </Dialog>
  );
}

// MoveOff: a node off a dead server. Its data stayed on that disk: it starts again elsewhere,
// best from a copy of another node's data. A validator needs the old server off for good.
function MoveOff({ ns, net, node, servers, onClose }: { ns: string; net: Network; node: NodeInfo; servers: Server[]; onClose: () => void }) {
  const val = node.Role === 'validator';
  const [host, setHost] = useState('');
  const sources = net.nodes.filter((n) => n.Role !== 'validator' && n.Phase === 'Running' && n.Name !== node.Name);
  const [from, setFrom] = useState(sources[0]?.Name ?? '');
  const stored = usePoll<Snapshot | null>(`/api/networks/${ns}/snapshot`, 60000).data;
  const [confirm, setConfirm] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const go = async () => {
    setBusy(true); setErr('');
    try { await api.post(`/api/networks/${ns}/nodes/${node.Name}/move`, { Host: host, BootstrapFrom: from, Confirm: confirm }); onClose(); }
    catch (e) { setErr((e as Error).message); setBusy(false); }
  };
  return (
    <Dialog title={`Move ${node.Name} off ${node.Host}`} onClose={onClose} footer={<>
      <button className="btn ghost" onClick={onClose}>Cancel</button>
      <button className={'btn ' + (val ? 'danger' : 'primary')} onClick={go} disabled={busy || !host || (val && confirm !== node.Host)}>Move node</button>
    </>}>
      <p>{node.Host} is down. {node.Name}'s data stays on its disk; the node starts again on the server you pick{val ? ', with its keys' : ''}.</p>
      <div className="grid2">
        <label className="field">New server
          <select value={host} onChange={(e) => setHost(e.target.value)}>
            <option value="">Choose a server</option>
            {servers.filter((s) => s.Ready && !s.Cordoned && s.Name !== node.Host).map((s) => <option key={s.Name} value={s.Name}>{s.Name} ({s.Nodes?.length ?? 0} nodes)</option>)}
          </select>
        </label>
        <label className="field">Start from
          <select value={from} onChange={(e) => setFrom(e.target.value)}>
            <option value="">Sync from the first block</option>
            {stored?.url && <option value="stored">The stored snapshot, height {stored.height} (checksum checked)</option>}
            {sources.map((n) => <option key={n.Name} value={n.Name}>A copy of {n.Name}'s data (faster)</option>)}
          </select>
        </label>
      </div>
      {val && <>
        <p className="error">Only if {node.Host} is powered off for good (deleted at the provider, say). If it still runs somewhere, cut off from the cluster, both copies sign and the validator is slashed.</p>
        <label className="field">Type <code>{node.Host}</code> to confirm it is off<input value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="off" /></label>
      </>}
      {err && <p className="error">{err}</p>}
    </Dialog>
  );
}

// envText / envMap: an app's environment changes as NAME=value lines, and back.
const envText = (m?: Record<string, string> | null) => Object.entries(m ?? {}).map(([k, v]) => `${k}=${v}`).join('\n');
function envMap(t: string) {
  const m: Record<string, string> = {};
  for (const l of t.split('\n').map((x) => x.trim()).filter((x) => x && !x.startsWith('#'))) {
    const i = l.indexOf('=');
    let v = l.slice(i + 1).trim();
    if (v.length >= 2 && (v[0] === '"' || v[0] === "'") && v[v.length - 1] === v[0]) v = v.slice(1, -1); // as in a .env file: Kubernetes would keep the quotes
    if (i > 0) m[l.slice(0, i).trim()] = v;
  }
  return m;
}
