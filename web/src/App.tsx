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
import { apply, applyLook, lookAtom, themeAtom } from './lib/theme';
import { DeveloperPlaces, Header } from './shell/Header';
import { Loading } from './ui';
import { usePlatform } from './lib/platform';
import { TrialKeys } from './apps/SandboxKeys';
import { Developer } from './apps/Developer';

/** moved is where the pages that became parts of the settings went, for old links. */
const moved: Record<string, string> = {
  '/preferences': 'instructions',
  '/security': 'security',
  '/connectors': 'connectors',
  '/archive': 'archive',
};

/** App is signed out (SignIn) or signed in (the shell); /me decides. */
export function App() {
  const lang = useAtomValue(langAtom);
  document.documentElement.lang = lang;
  apply(useAtomValue(themeAtom));
  const t = useT();
  const client = useQueryClient();
  const me = useQuery({
    queryKey: ['me'],
    queryFn: () => request<Me>('GET', '/me'),
    retry: (n, err) => !(err instanceof ApiError && err.status === 401) && n < 2,
  });
  const platform = usePlatform();
  applyLook(useAtomValue(lookAtom), platform.look);
  if (me.isLoading || platform.isPending) return <Loading className="p-6" />;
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
    const ended = await request<{ end_session_url?: string }>('POST', '/auth/logout').catch(() => undefined);
    client.clear();
    // Where a provider signs people in, signing out ends there.
    window.location.assign(ended?.end_session_url || '/');
  };
  return (
    <Routes>
      <Route
        path="/admin"
        element={
          me.data.administers ? (
            <Framed me={me.data} onSignOut={signOut}>
              <Admin />
            </Framed>
          ) : (
            <Navigate to="/" replace />
          )
        }
      />
      <Route path="/oauth/consent" element={<Consent />} />
      <Route
        path="/settings/:part?"
        element={
          <Framed me={me.data} onSignOut={signOut}>
            <Settings me={me.data} />
          </Framed>
        }
      />
      {[
        { path: '/keys', page: <TrialKeys /> },
        { path: '/developer', page: <Developer me={me.data} /> },
      ].map(({ path, page }) => (
        <Route
          key={path}
          path={path}
          element={
            platform.has('developer') ? (
              <Framed me={me.data!} onSignOut={signOut}>
                <div className="flex h-full flex-col">
                  <nav aria-label={t('shell.places')} className="flex shrink-0 gap-1 overflow-x-auto border-b border-line bg-card px-2 py-1 md:hidden">
                    <DeveloperPlaces />
                  </nav>
                  <div className="min-h-0 flex-1">{page}</div>
                </div>
              </Framed>
            ) : (
              <Navigate to={platform.home} replace />
            )
          }
        />
      ))}
      {!platform.has('assistant') && ['/', '/c/:id', '*'].map((path) => <Route key={path} path={path} element={<Navigate to={platform.home} replace />} />)}
      {Object.entries(moved).map(([from, part]) => (
        <Route key={from} path={from} element={<Navigate to={settingsPath(part)} replace />} />
      ))}
      {['/apps', '/blocks'].map((path) => (
        <Route
          key={path}
          path={path}
          element={
            <Shell me={me.data!} onSignOut={signOut}>
              <Apps me={me.data!} blocks={path === '/blocks'} />
            </Shell>
          }
        />
      ))}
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
      {platform.has('assistant') && ['/c/:id', '*'].map((path) => <Route key={path} path={path} element={<Shell me={me.data} onSignOut={signOut} />} />)}
    </Routes>
  );
}

/** Back leaves the shell for a server address (/oauth2/auth) after signing in. */
function Back({ to }: { to: string }) {
  useEffect(() => window.location.assign(to), [to]);
  return <Loading className="p-6" />;
}

/** Framed is a page with places of its own beside it, under the header. */
function Framed({ me, onSignOut, children }: { me: Me; onSignOut: () => void; children: ReactNode }) {
  return (
    <div className="flex h-full flex-col bg-page">
      <Header me={me} onSignOut={onSignOut} />
      <div className="min-h-0 flex-1">{children}</div>
    </div>
  );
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
    <div className="flex h-full flex-col bg-page">
      <Header me={me} onSignOut={onSignOut} onMenu={() => setOpen(true)} />
      <div className="flex min-h-0 flex-1">
        <aside
          className={`fixed inset-y-0 left-0 z-40 w-80 max-w-[85vw] border-r border-line bg-card transition-transform md:static md:z-auto md:translate-x-0 ${
            open ? 'translate-x-0 shadow-xl' : '-translate-x-full'
          } ${children ? 'md:hidden' : ''}`}
        >
          <Sidebar me={me} current={id} onOpen={go} />
        </aside>
        {open && <button type="button" aria-label={t('shell.menu')} className="fixed inset-0 z-35 bg-black/50 md:hidden" onClick={() => setOpen(false)} />}
        <main className="min-w-0 flex-1 overflow-hidden">
          {children ?? <Chat id={id} onStarted={(started) => navigate(`/c/${started}`, { replace: true })} />}
        </main>
      </div>
    </div>
  );
}
