import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { api, mode, type NodeInfo, type Sample } from './api';

// Icons: inline strokes (Lucide geometry), decorative unless labelled by their button.
const paths: Record<string, string> = {
  server: 'M3 4h18v6H3zM3 14h18v6H3zM7 7h.01M7 17h.01',
  network: 'M12 3v6M5 21v-4h14v4M12 9a3 3 0 1 0 0 .01M5 17v-2a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v2',
  grid: 'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
  gauge: 'M4 20V10M10 20V4M16 20v-7M22 20H2',
  plus: 'M12 5v14M5 12h14',
  restart: 'M3 12a9 9 0 1 0 3-6.7L3 8M3 3v5h5',
  pause: 'M8 5v14M16 5v14',
  play: 'M7 4l13 8-13 8z',
  trash: 'M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3',
  logs: 'M4 6h16M4 12h16M4 18h10',
  link: 'M14 4h6v6M20 4l-9 9M18 14v6H4V6h6',
  settings: 'M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-2.9 1.2V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-2.9-1.2l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1A1.7 1.7 0 0 0 3 14.9H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.2-2.9l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1A1.7 1.7 0 0 0 10 3.1V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 2.9 1.2l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0 1.2 2.9H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z',
  out: 'M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9',
  move: 'M5 12h14M13 6l6 6-6 6',
  x: 'M6 6l12 12M18 6L6 18',
  unlock: 'M5 11h14v10H5zM8 11V7a4 4 0 0 1 7.7-1.5',
  ban: 'M5.6 5.6l12.8 12.8M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z',
  mark: 'M4 6l4-3 4 3 4-3 4 3v12l-4 3-4-3-4 3-4-3z',
};

export function Icon({ name, size = 18 }: { name: keyof typeof paths | string; size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8}
      strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d={paths[name]} />
    </svg>
  );
}

// usePoll: data from a GET, refreshed every ms; reload() after a change.
export function usePoll<T>(path: string | null, ms = 5000) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState('');
  const load = useCallback(async () => {
    if (!path) return;
    try { setData(await api.get<T>(path)); setError(''); } catch (e) { setError(String((e as Error).message)); }
  }, [path]);
  useEffect(() => {
    setData(null);
    load();
    const t = setInterval(load, ms);
    return () => clearInterval(t);
  }, [load, ms]);
  return { data, error, reload: load };
}

export function Dialog({ title, children, footer, onClose, wide }: {
  title: string; children: ReactNode; footer?: ReactNode; onClose: () => void; wide?: boolean;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  // once, on opening: onClose is a new function on every render of the caller (typing, polling),
  // and focusing again then pulled the cursor out of the field
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === 'Escape' && close.current();
    window.addEventListener('keydown', k);
    const d = ref.current;
    (d?.querySelector<HTMLElement>('.body input,.body select,.body textarea') ?? d?.querySelector<HTMLElement>('footer button'))?.focus();
    return () => window.removeEventListener('keydown', k);
  }, []);
  return (
    <div className="scrim" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className={'dialog' + (wide ? ' wide' : '')} role="dialog" aria-modal="true" aria-label={title} ref={ref}>
        <header>
          <h2>{title}</h2>
          <button className="btn icon ghost" onClick={onClose} aria-label="Close"><Icon name="x" /></button>
        </header>
        <div className="body">{children}</div>
        {footer && <footer>{footer}</footer>}
      </div>
    </div>
  );
}

// Confirm: a dialog for one risky action; with `typed`, the name must be typed to go on.
export function Confirm({ title, children, action, danger, typed, onDo, onClose }: {
  title: string; children: ReactNode; action: string; danger?: boolean; typed?: string;
  onDo: () => Promise<unknown>; onClose: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [text, setText] = useState('');
  const go = async () => {
    setBusy(true); setErr('');
    try { await onDo(); onClose(); } catch (e) { setErr((e as Error).message); setBusy(false); }
  };
  return (
    <Dialog title={title} onClose={onClose} footer={<>
      <button className="btn ghost" onClick={onClose}>Cancel</button>
      <button className={'btn ' + (danger ? 'danger' : 'primary')} disabled={busy || (!!typed && text !== typed)} onClick={go}>
        {busy ? 'Working…' : action}
      </button>
    </>}>
      <div>{children}</div>
      {typed && (
        <label className="field">Type <code>{typed}</code> to confirm
          <input value={text} onChange={(e) => setText(e.target.value)} autoComplete="off" />
        </label>
      )}
      {err && <p className="error">{err}</p>}
    </Dialog>
  );
}

// StreamLog: the text of a long task, kept scrolled to its end.
export function StreamLog({ text }: { text: string }) {
  const ref = useRef<HTMLPreElement>(null);
  useEffect(() => { ref.current && (ref.current.scrollTop = ref.current.scrollHeight); }, [text]);
  const lines = text.split('\n');
  return (
    <pre className="log" ref={ref} aria-live="polite">
      {lines.map((l, i) => (
        <span key={i} className={l.startsWith('failed:') ? 'fail' : l === 'done' ? 'done' : undefined}>{l + '\n'}</span>
      ))}
    </pre>
  );
}

export function phaseOf(n: Pick<NodeInfo, 'Phase' | 'CatchingUp' | 'Alerts'> & { Moving?: string }): { cls: string; text: string } {
  if (n.Phase === 'Held' && n.Moving) return { cls: 'warn', text: 'Moving' };
  if (n.Phase === 'Running' && n.CatchingUp) return { cls: 'warn', text: 'Syncing' };
  if (n.Phase === 'Running' && n.Alerts?.length) return { cls: 'warn', text: 'Running, alert' };
  return {
    Running: { cls: 'ok', text: 'Running' }, Held: { cls: 'held', text: 'Held' }, Down: { cls: 'bad', text: 'Down' },
    Starting: { cls: 'warn', text: 'Starting' }, Pending: { cls: '', text: 'Pending' },
  }[n.Phase] ?? { cls: '', text: n.Phase || 'Pending' };
}

export function Status({ cls, text }: { cls: string; text: string }) {
  return <span className="status"><span className={'dot ' + cls} />{text}</span>;
}

export function Meter({ label, used, total, fmt }: { label: string; used: number; total: number; fmt: (n: number) => string }) {
  const p = total ? Math.min(100, (used / total) * 100) : 0;
  const cls = p >= 90 ? 'bad' : p >= 75 ? 'warn' : '';
  return (
    <div className="meter" title={`${label}: ${fmt(used)} of ${fmt(total)}`}>
      <span>{label} <b>{total ? Math.round(p) + '%' : '–'}</b></span>
      <div className="bar" role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(p)}>
        <i className={cls} style={{ width: p + '%' }} />
      </div>
    </div>
  );
}

// Spark: one hour of a resource (percent), a line on a 0..100 scale.
export function Spark({ data, k, color }: { data: Sample[]; k: 'CPU' | 'Mem' | 'Disk'; color: string }) {
  if (data.length < 2) return <svg className="spark" aria-hidden="true" />;
  const w = 300, h = 44;
  const t0 = data[0].T, t1 = data[data.length - 1].T || t0 + 1;
  const pts = data.map((s) => `${(((s.T - t0) / (t1 - t0 || 1)) * w).toFixed(1)},${(h - (s[k] / 100) * (h - 4) - 2).toFixed(1)}`);
  return (
    <svg className="spark" viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" role="img"
      aria-label={`${k} over the last hour, now ${data[data.length - 1][k]}%`}>
      <polyline points={pts.join(' ')} fill="none" stroke={color} strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

export const bytes = (n: number) => {
  if (!n) return '0';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)));
  return (n / 1024 ** i).toFixed(i > 2 ? 1 : 0) + ' ' + u[i];
};
export const cores = (n: number) => (n < 10 ? n.toFixed(1) : Math.round(n)) + ' cores';
export const ago = (iso: string | null) => {
  if (!iso) return '';
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  return s < 90 ? `${Math.round(s)} s ago` : s < 5400 ? `${Math.round(s / 60)} min ago` : s < 129600 ? `${Math.round(s / 3600)} h ago` : `${Math.round(s / 86400)} d ago`;
};

// spread: why a validator placement is unsafe, '' if fine (as the server checks it): a server
// with a third or more of the validators stops the chain when it goes down.
export function spread(hosts: string[]): string {
  const count: Record<string, number> = {};
  hosts.forEach((h) => { count[h] = (count[h] ?? 0) + 1; });
  const bad = Object.entries(count).find(([, c]) => c * 3 >= hosts.length);
  return bad ? `${bad[0]} holds ${bad[1]} of ${hosts.length} validators: if it goes down, the chain stops. Use at least 4 servers, with at most a third of the validators on each.` : '';
}

export function Copy({ text }: { text: string }) {
  const [done, setDone] = useState(false);
  return <button className="btn ghost" disabled={!text} onClick={() => navigator.clipboard.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1500); })}>
    {done ? 'Copied' : 'Copy'}</button>;
}

// useReauth: the password and code for a sensitive action (keys), or nothing within the 10 minutes
// after the last login or check: the server says how long is left.
export function useReauth() {
  const [pw, setPw] = useState('');
  const [code, setCode] = useState('');
  const [fresh, setFresh] = useState(0);
  useEffect(() => { api.get('/api/state').then((s) => setFresh(Number(s.fresh) || 0)).catch(() => setFresh(0)); }, []);
  const skip = mode.noLogin || fresh > 10;
  return {
    ready: skip || (pw !== '' && code.length === 6),
    body: skip ? { Password: '', Code: '' } : { Password: pw, Code: code.trim() },
    fields: mode.noLogin ? null : skip
      ? <p className="note">You signed in a few minutes ago: no password or code needed.</p>
      : <div className="grid2">
          <label className="field">Password<input type="password" value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="current-password" /></label>
          <label className="field">Authenticator code<input inputMode="numeric" value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} autoComplete="one-time-code" /></label>
        </div>,
  };
}
