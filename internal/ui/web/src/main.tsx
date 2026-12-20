import { StrictMode, useCallback, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import '@fontsource/fira-sans/400.css';
import '@fontsource/fira-sans/500.css';
import '@fontsource/fira-sans/600.css';
import '@fontsource/fira-code/400.css';
import './style.css';
import { api, mode, type NetSummary } from './api';
import { Icon, usePoll } from './ui';
import { Gate } from './pages/Gate';
import { Overview } from './pages/Overview';
import { Servers, ServerPage } from './pages/Servers';
import { Resources } from './pages/Resources';
import { NetworkPage } from './pages/Network';
import { NewNetwork } from './pages/NewNetwork';
import { Settings } from './pages/Settings';

// Routes live in the hash: #/servers, #/n/<network>/<tab>, ...
function useRoute() {
  const [h, setH] = useState(location.hash.slice(1) || '/');
  useEffect(() => {
    const f = () => setH(location.hash.slice(1) || '/');
    window.addEventListener('hashchange', f);
    return () => window.removeEventListener('hashchange', f);
  }, []);
  return h.split('/').filter(Boolean);
}

function App() {
  const [state, setState] = useState<{ setup: boolean; loggedIn: boolean; noLogin?: boolean } | null>(null);
  const check = useCallback(() => api.get('/api/state').then((s) => { mode.noLogin = !!s.noLogin; setState(s); }).catch(() => setState({ setup: false, loggedIn: false })), []);
  useEffect(() => {
    check();
    const out = () => setState((s) => (s ? { ...s, loggedIn: false } : s));
    window.addEventListener('node-man:logout', out);
    return () => window.removeEventListener('node-man:logout', out);
  }, [check]);
  if (!state) return null;
  if (!state.loggedIn) return <Gate setup={state.setup} onIn={check} />;
  return <>{state.noLogin && <div className="testmode" role="alert">Test mode: no login (NODE_MAN_UI_NO_LOGIN). Anyone who reaches this page controls every network. Never on a real server.</div>}<Console /></>;
}

function Console() {
  const r = useRoute();
  const nets = usePoll<NetSummary[]>('/api/networks', 10000);
  const on = (p: string) => ('/' + r.join('/')).startsWith(p);
  let page;
  if (r[0] === 'servers' && r[1]) page = <ServerPage name={r[1]} />;
  else if (r[0] === 'servers') page = <Servers />;
  else if (r[0] === 'resources') page = <Resources />;
  else if (r[0] === 'new') page = <NewNetwork onMade={() => nets.reload()} />;
  else if (r[0] === 'n' && r[1]) page = <NetworkPage ns={r[1]} tab={r[2] || 'nodes'} node={r[3]} onGone={() => nets.reload()} />;
  else if (r[0] === 'settings') page = <Settings />;
  else page = <Overview nets={nets.data} />;
  return (
    <div className="frame">
      <nav className="rail" aria-label="Main">
        <div className="brand"><Icon name="mark" size={22} /><span>node-man</span></div>
        <a href="#/" className={r.length === 0 ? 'on' : ''}><Icon name="grid" />Overview</a>
        <a href="#/servers" className={on('/servers') ? 'on' : ''}><Icon name="server" />Servers</a>
        <a href="#/resources" className={on('/resources') ? 'on' : ''}><Icon name="gauge" />Resources</a>
        <div className="group">Networks
          <a href="#/new" className="btn icon ghost" aria-label="New network" title="New network" style={{ padding: 0, minHeight: 28, width: 28, justifyContent: 'center' }}><Icon name="plus" size={16} /></a>
        </div>
        {(nets.data ?? []).map((n) => (
          <a key={n.Namespace} href={`#/n/${n.Namespace}`} className={on('/n/' + n.Namespace) ? 'on' : ''}>
            <span className={'dot ' + (n.Alerts ? 'warn' : n.Running === n.Nodes ? 'ok' : 'bad')} />
            {n.Namespace}
          </a>
        ))}
        {nets.data?.length === 0 && <a href="#/new" className="muted"><Icon name="plus" />New network</a>}
        <div className="spacer" />
        <a href="#/settings" className={on('/settings') ? 'on' : ''}><Icon name="settings" />Settings</a>
        <button className="navbtn" onClick={() => api.post('/api/logout').finally(() => location.reload())}><Icon name="out" />Log out</button>
      </nav>
      <main>{page}</main>
    </div>
  );
}

createRoot(document.getElementById('root')!).render(<StrictMode><App /></StrictMode>);
