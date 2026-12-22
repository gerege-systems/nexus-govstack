import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { Navigate, Route, Routes, useLocation, useNavigate, useParams } from 'react-router';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useAtomValue } from 'jotai';
import type { Me } from './lib/types';
import { ApiError, request } from './lib/api';
import { langAtom, useT } from './lib/i18n';
import { SignIn } from './auth/SignIn';
import { EIDReturn } from './auth/EIDReturn';
import { Setup } from './auth/Setup';
import { Sidebar } from './shell/Sidebar';
import { Admin } from './admin/Admin';
import { Chat } from './chat/Chat';
import { Apps } from './apps/Apps';
import { Tab } from './apps/Tab';
import { Consent } from './auth/Consent';
import { Shared } from './share/Shared';
import { takeShareToken } from './share/token';
import { ConnectorCallback } from './connectors/Connectors';
import { Settings } from './settings/Settings';
import { settingsPath } from './settings/path';
import { safeNext } from './apps/protocol';
import { apply, themeAtom } from './lib/theme';
import { Icon } from './shell/icons';
import { Loading } from './ui';

/** moved is where the pages that became parts of the settings went, for old links. */
const moved: Record<string, string> = {
  '/preferences': 'instructions',
  '/security': 'security',
  '/connectors': 'connectors',
  '/developer': 'developer',
  '/archive': 'archive',
};

/** App is signed out (SignIn) or signed in (the shell); /me decides. */
export function App() {
  const lang = useAtomValue(langAtom);
  document.documentElement.lang = lang;
  apply(useAtomValue(themeAtom));
  const client = useQueryClient();
  const me = useQuery({
    queryKey: ['me'],
    queryFn: () => request<Me>('GET', '/me'),
    retry: (n, err) => !(err instanceof ApiError && err.status === 401) && n < 2,
  });
  if (me.isLoading) return <Loading className="p-6" />;
  // The first administrator's page stands on its own, signed in or not (auth/Setup).
  if (window.location.pathname === '/setup') return <Setup />;
  if (window.location.pathname === '/auth/eid/callback') return <EIDReturn />;
  // Before the sign-in page: the token must not go into its return address.
  if (/^\/s(\/|$)/.test(window.location.pathname)) takeShareToken();
  // /login?next= is where the authorization server sends somebody who is not
  // signed in; once they are, the browser goes back there (Back).
  const next = window.location.pathname === '/login' ? safeNext(new URLSearchParams(window.location.search).get('next')) : null;
  if (!me.data) {
    return (
      <SignIn
        next={next ?? window.location.pathname + window.location.search}
        onSignedIn={() => (next ? window.location.assign(next) : void client.invalidateQueries({ queryKey: ['me'] }))}
      />
    );
  }
  if (next) return <Back to={next} />;
  const signOut = async () => {
    await request('POST', '/auth/logout').catch(() => undefined);
    client.clear();
    window.location.assign('/');
  };
  return (
    <Routes>
      <Route path="/admin" element={me.data.administers ? <Admin /> : <Navigate to="/" replace />} />
      <Route path="/oauth/consent" element={<Consent />} />
      <Route path="/settings/:part?" element={<Settings me={me.data} />} />
      {Object.entries(moved).map(([from, part]) => (
        <Route key={from} path={from} element={<Navigate to={settingsPath(part)} replace />} />
      ))}
      <Route
        path="/apps"
        element={
          <Shell me={me.data} onSignOut={signOut}>
            <Apps me={me.data} />
          </Shell>
        }
      />
      <Route
        path="/apps/:slug"
        element={
          <Shell me={me.data} onSignOut={signOut}>
            <Tab />
          </Shell>
        }
      />
      <Route path="/connectors/callback" element={<ConnectorCallback />} />
      <Route
        path="/s/:token?"
        element={
          <Shell me={me.data} onSignOut={signOut}>
            <Shared />
          </Shell>
        }
      />
      <Route path="/c/:id" element={<Shell me={me.data} onSignOut={signOut} />} />
      <Route path="*" element={<Shell me={me.data} onSignOut={signOut} />} />
    </Routes>
  );
}

/** Back leaves the shell for a server address (/oauth2/auth) after signing in. */
function Back({ to }: { to: string }) {
  useEffect(() => window.location.assign(to), [to]);
  return <Loading className="p-6" />;
}

function Shell({ me, onSignOut, children }: { me: Me; onSignOut: () => void; children?: ReactNode }) {
  const t = useT();
  const { id = null } = useParams();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const { pathname } = useLocation();
  useEffect(() => setOpen(false), [pathname]);
  const go = (next: string | null) => {
    setOpen(false);
    navigate(next ? `/c/${next}` : '/');
  };
  return (
    <div className="flex h-full bg-panel">
      <aside
        className={`fixed inset-y-0 left-0 z-20 w-72 bg-panel transition-transform md:static md:translate-x-0 ${
          open ? 'translate-x-0 shadow-xl' : '-translate-x-full'
        }`}
      >
        <Sidebar me={me} current={id} onOpen={go} onSignOut={onSignOut} />
      </aside>
      {open && <button type="button" aria-label={t('shell.menu')} className="fixed inset-0 z-10 bg-black/30 md:hidden" onClick={() => setOpen(false)} />}
      <main className="flex min-w-0 flex-1 flex-col bg-page md:my-2 md:mr-2 md:rounded-2xl md:border md:border-line md:shadow-sm">
        <header className="flex items-center gap-2 px-3 py-2 md:hidden">
          <button type="button" aria-label={t('shell.menu')} className="rounded-lg p-1.5 hover:bg-muted" onClick={() => setOpen(true)}>
            <Icon name="menu" />
          </button>
          <span className="truncate font-semibold">{t('app.name')}</span>
        </header>
        <div className="min-h-0 flex-1 overflow-hidden md:rounded-2xl">
          {children ?? <Chat id={id} onStarted={(started) => navigate(`/c/${started}`, { replace: true })} />}
        </div>
      </main>
    </div>
  );
}
