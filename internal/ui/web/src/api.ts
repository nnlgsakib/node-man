// The dashboard's API (internal/ui). Changes carry X-Node-Man; a 401 sends you to the login.

export class HttpError extends Error {
  constructor(public status: number, message: string) { super(message); }
}

async function call(method: string, path: string, body?: unknown): Promise<Response> {
  const r = await fetch(path, {
    method,
    headers: { 'Content-Type': 'application/json', 'X-Node-Man': '1' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (r.status === 401 && !path.startsWith('/api/login') && !path.startsWith('/api/setup')) {
    window.dispatchEvent(new Event('node-man:logout'));
  }
  if (!r.ok) throw new HttpError(r.status, (await r.text()).trim() || r.statusText);
  return r;
}

// Set from /api/state: the dashboard runs without login (test clusters, NODE_MAN_UI_NO_LOGIN=1).
export const mode = { noLogin: false };

export const api = {
  get: async <T = any>(p: string): Promise<T> => (await call('GET', p)).json(),
  post: async <T = any>(p: string, b: unknown = {}): Promise<T> => (await call('POST', p, b)).json(),
  put: async <T = any>(p: string, b: unknown): Promise<T> => (await call('PUT', p, b)).json(),
  del: async <T = any>(p: string): Promise<T> => (await call('DELETE', p)).json(),
  // a file from a POST (key export): saved under name
  download: async (p: string, b: unknown, name: string) => {
    const url = URL.createObjectURL(await (await call('POST', p, b)).blob());
    const a = Object.assign(document.createElement('a'), { href: url, download: name });
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  },
  // a long task: its text lines as they come; resolves with the last line
  stream: async (method: string, p: string, b: unknown, onText: (all: string) => void, signal?: AbortSignal) => {
    const r = await fetch(p, {
      method, signal,
      headers: { 'Content-Type': 'application/json', 'X-Node-Man': '1' },
      body: b === undefined ? undefined : JSON.stringify(b),
    });
    if (!r.ok) throw new HttpError(r.status, (await r.text()).trim());
    const rd = r.body!.getReader();
    const dec = new TextDecoder();
    let all = '';
    for (;;) {
      const { done, value } = await rd.read();
      if (done) break;
      all += dec.decode(value, { stream: true });
      onText(all);
    }
    return all.trim().split('\n').pop() ?? '';
  },
};

export interface Sample { T: number; CPU: number; Mem: number; Disk: number }
export interface Slot { Network: string; Name: string; Role: string; Phase: string; CatchingUp: boolean; Alerts: number }
export interface Server {
  Name: string; IP: string; PublicIP: string; OS: string; Version: string;
  Ready: boolean; Control: boolean; Cordoned: boolean;
  CPU: number; Mem: number; CPUUsed: number; MemUsed: number; Disk: number; DiskUsed: number;
  Nodes: Slot[] | null; Pods: number; History: Sample[] | null;
}
// App: one thing that runs on a server and what it uses now (cores, bytes, bytes per second; Disk -1: not known).
export interface App {
  Namespace: string; Name: string; Server: string; Role: string;
  Kind: 'node' | 'explorer' | 'faucet' | 'node-man' | 'system';
  CPU: number; Mem: number; Disk: number; Rx: number; Tx: number;
  Trend?: { T: number[]; CPU: number[]; Mem: number[]; Net: number[] };
}
export interface Endpoint { name: string; host: string; role: string; port: string }
export interface Upgrade { name: string; image: string; mode: 'rolling' | 'at-height'; height?: number }
export interface NetSummary {
  Namespace: string; Chain: string; Kind: string; Image: string; ChainID: string;
  Nodes: number; Running: number; Alerts: number; Validators: number; Height: number;
  Explorer: boolean; Endpoints: Endpoint[] | null;
}
export interface NodeInfo {
  Name: string; Role: string; Host: string; Phase: string; Held: string; Image: string;
  PendingUpgrade: string; Storage: string; Height: string; Peers: string; ValidatorStatus: string;
  Hold: boolean; Outdated: boolean; CatchingUp: boolean; Restarts: number;
  Alerts: string[] | null; Fields: Record<string, string> | null; Since: string | null;
  Moving: string; // the server it is being moved to
}
// Transfer: a node on its way to another server (internal/ui/transfer.go).
export interface Transfer {
  To: string; From: string; Phase: 'copy' | 'final' | 'swap' | 'start'; Error: string; Stopped: string | null;
  Progress: { Pass: number; Final: boolean; Done: number; Total: number };
}
// Snapshot: the newest copy of a network's data in the storage of Settings.
export interface Snapshot { chain: string; height: string; time: string; sha256: string; size: number; key: string; url?: string }
export interface NetEvent { Time: string; Type: string; Object: string; Reason: string; Message: string }
export interface Network {
  summary: NetSummary; roles: string[]; nodes: NodeInfo[]; events: NetEvent[];
  chain: { image: string; upgrades: Upgrade[] | null; endpoints: Endpoint[] | null;
    ingress: { className?: string; annotations?: Record<string, string> } | null; vars: Record<string, string> };
}
export interface Kind { Name: string; Roles: string[]; Profiles: Record<string, string>; Explorer: boolean; Image: string; AdminNote?: string }
