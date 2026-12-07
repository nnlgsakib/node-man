import type { NetSummary, Server, Slot } from '../api';
import { Icon, Meter, Status, bytes, cores, phaseOf, spread, usePoll } from '../ui';

// The rack: every server as a unit, its nodes as slots lit by their state. Then the networks.
export function Rack({ servers }: { servers: Server[] }) {
  return (
    <div className="rack">
      {servers.map((s) => (
        <div key={s.Name} className={'unit' + (s.Cordoned ? ' cordoned' : '')}>
          <span className={'led ' + (s.Ready ? 'ok' : 'bad')} title={s.Ready ? 'Ready' : 'Not ready'} />
          <div className="who">
            <a href={`#/servers/${s.Name}`}>{s.Name}</a>
            <span className="mono">{s.PublicIP || s.IP}{s.Cordoned ? ', no new nodes' : ''}</span>
          </div>
          <div className="slots">
            {(s.Nodes ?? []).map((n) => <NodeSlot key={n.Network + n.Name} n={n} />)}
            {!s.Nodes?.length && <span className="slot emptyslot">No nodes</span>}
          </div>
          <div className="meters">
            <Meter label="CPU" used={s.CPUUsed} total={s.CPU} fmt={cores} />
            <Meter label="Memory" used={s.MemUsed} total={s.Mem} fmt={bytes} />
            <Meter label="Disk" used={s.DiskUsed} total={s.Disk} fmt={bytes} />
          </div>
        </div>
      ))}
    </div>
  );
}

function NodeSlot({ n }: { n: Slot }) {
  const p = phaseOf({ Phase: n.Phase, CatchingUp: n.CatchingUp, Alerts: n.Alerts ? ['x'] : null });
  return (
    <a className="slot" href={`#/n/${n.Network}`} title={`${n.Network}/${n.Name}: ${n.Role}, ${p.text}`}>
      <span className={'dot ' + p.cls} />
      {n.Name}<span className="net">{n.Network}</span>
    </a>
  );
}

export function Overview({ nets }: { nets: NetSummary[] | null }) {
  const servers = usePoll<Server[]>('/api/servers', 15000);
  const list = servers.data ?? [];
  const nodes = list.reduce((a, s) => a + (s.Nodes?.length ?? 0), 0);
  // per network, where its validators run
  const vals: Record<string, string[]> = {};
  list.forEach((s) => s.Nodes?.forEach((n) => { if (n.Role === 'validator') (vals[n.Network] ??= []).push(s.Name); }));
  const risks = Object.entries(vals).map(([net, hosts]) => [net, spread(hosts)]).filter(([, why]) => why);
  return (
    <div className="page">
      <div className="head">
        <div>
          <h1>Overview</h1>
          <p className="sub">{list.length} servers, {nodes} nodes, {nets?.length ?? 0} networks</p>
        </div>
        <div className="row">
          <a className="btn" href="#/servers" role="button"><Icon name="plus" />Add server</a>
          <a className="btn primary" href="#/new" role="button"><Icon name="plus" />New network</a>
        </div>
      </div>
      {servers.error && <p className="error">{servers.error}</p>}
      {risks.map(([net, why]) => <p key={net} className="error"><b>{net}</b>: {why}</p>)}
      <section className="panel">
        <div className="phead"><h2>Fleet</h2><span className="note">Each node is lit by its state; click it to open its network</span></div>
        <div className="pbody"><Rack servers={list} /></div>
      </section>
      <section style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
        <h2>Networks</h2>
        {nets?.length === 0 && (
          <div className="panel empty">
            <p>No networks yet. A network is one chain (devnet, testnet, mainnet) with its own genesis, nodes and explorer.</p>
            <a className="btn primary" href="#/new" role="button"><Icon name="plus" />New network</a>
          </div>
        )}
        <div className="nets">{(nets ?? []).map((n) => <NetCard key={n.Namespace} n={n} />)}</div>
      </section>
    </div>
  );
}

export function NetCard({ n }: { n: NetSummary }) {
  const st = n.Alerts ? { cls: 'warn', text: `${n.Alerts} alert${n.Alerts > 1 ? 's' : ''}` }
    : n.Running === n.Nodes ? { cls: 'ok', text: 'All nodes running' } : { cls: 'bad', text: `${n.Nodes - n.Running} not running` };
  return (
    <a className="panel net" href={`#/n/${n.Namespace}`}>
      <div className="row" style={{ justifyContent: 'space-between' }}>
        <h2>{n.Namespace}</h2>
        <Status {...st} />
      </div>
      <div>
        <div className="height">{n.Height ? n.Height.toLocaleString() : '–'}</div>
        <span className="note">block height</span>
      </div>
      <div className="facts">
        <span><b>{n.Running}/{n.Nodes}</b> nodes running</span>
        <span><b>{n.Validators}</b> validators</span>
        <span>{n.Explorer ? 'Explorer on' : 'No explorer'}</span>
      </div>
      <code className="muted">{n.ChainID}</code>
    </a>
  );
}
