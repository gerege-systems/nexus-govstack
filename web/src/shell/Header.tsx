import type { ReactNode } from 'react';
import { Link, NavLink, useLocation } from 'react-router';
import { useSetAtom } from 'jotai';
import { useQuery } from '@tanstack/react-query';
import type { Me, StoreApp } from '../lib/types';
import { langAtom, useT } from '../lib/i18n';
import { request } from '../lib/api';
import { usePlatform } from '../lib/platform';
import { Account } from './Account';
import { Icon } from './icons';
import { Mark } from './Mark';

/**
 * Header is over every page of the platform: the way to the assistant, the
 * apps that open here, all the apps, and the person signed in. On a phone the
 * places are behind the menu button, when the page has one, and the account
 * and the language stay.
 */
export function Header({ me, onSignOut, onMenu }: { me: Me; onSignOut: () => void; onMenu?: () => void }) {
  const t = useT();
  const setLang = useSetAtom(langAtom);
  const { pathname } = useLocation();
  const platform = usePlatform();
  const chat = pathname === '/' || pathname.startsWith('/c/');
  return (
    <header className="look-header relative z-30 flex h-16 shrink-0 items-center gap-2 border-b border-line bg-card px-3 md:h-[4.5rem] md:gap-6 md:px-6">
      {onMenu && (
        <button type="button" aria-label={t('shell.menu')} className="rounded-lg p-1.5 hover:bg-muted md:hidden" onClick={onMenu}>
          <Icon name="menu" />
        </button>
      )}
      <Link to={platform.home} className="flex min-w-0 items-center gap-2.5 font-head text-lg font-extrabold tracking-tight md:shrink-0">
        <Mark />
        <span className="truncate">{platform.name}</span>
      </Link>
      <nav aria-label={t('shell.places')} className="hidden min-w-0 flex-1 items-center gap-1 md:flex">
        {platform.has('assistant') && (
          <Place to="/" current={chat}>
            {t('shell.assistant')}
          </Place>
        )}
        {platform.has('apps') && (
          <>
            <Framed team={me.workspace_type === 'team'} />
            <Place to="/blocks" current={pathname === '/blocks'}>
              {t('shell.blocks')}
            </Place>
            <Place to="/apps" current={pathname === '/apps'}>
              {t('shell.apps')}
            </Place>
          </>
        )}
        {platform.has('developer') && <DeveloperPlaces />}
      </nav>
      <span className="flex-1 md:hidden" />
      {platform.docs && (
        <a href={platform.docs} className={`${place} font-medium hover:bg-muted`}>
          {t('shell.docs')}
        </a>
      )}
      <Account me={me} onSignOut={onSignOut} />
      <button
        type="button"
        aria-label={t('common.lang')}
        className="shrink-0 rounded-full px-2 py-2 font-medium hover:bg-muted md:px-3.5"
        onClick={() => setLang((l) => (l === 'mn' ? 'en' : 'mn'))}
      >
        <span className="md:hidden">{t('common.langShort')}</span>
        <span className="hidden md:inline">{t('common.lang')}</span>
      </button>
    </header>
  );
}

const place = 'shrink-0 rounded-full px-3.5 py-2 whitespace-nowrap';
const here = 'bg-accent font-semibold text-link';

function Place({ to, current, children }: { to: string; current: boolean; children: ReactNode }) {
  return (
    <Link to={to} aria-current={current ? 'page' : undefined} className={`${place} ${current ? here : 'font-medium hover:bg-muted'}`}>
      {children}
    </Link>
  );
}

/** DeveloperPlaces are the two pages for developers: in the header, and above the page on a phone, which has no menu for them. */
export function DeveloperPlaces() {
  const t = useT();
  const { pathname } = useLocation();
  return (
    <>
      <Place to="/keys" current={pathname === '/keys'}>
        {t('sandbox.title')}
      </Place>
      <Place to="/developer" current={pathname === '/developer'}>
        {t('dev.title')}
      </Place>
    </>
  );
}

/** Framed are the apps a person has that open in a tab here, one after another; many of them scroll. */
function Framed({ team }: { team: boolean }) {
  const mine = useQuery({ queryKey: ['apps', 'me'], queryFn: () => request<StoreApp[]>('GET', '/me/apps') });
  const theirs = useQuery({ queryKey: ['apps', 'workspace'], queryFn: () => request<StoreApp[]>('GET', '/catalog/apps'), enabled: team });
  const apps = [mine.data, theirs.data]
    .flatMap((list) => (Array.isArray(list) ? list : []))
    .filter((a) => a.installed && a.enabled && a.manifest?.external?.launch_url && a.manifest.external.embed === 'iframe');
  if (apps.length === 0) return null;
  return (
    <div className="flex min-w-0 gap-1 overflow-x-auto p-1 [scrollbar-width:none]">
      {apps.map((a) => (
        <NavLink
          key={a.id}
          to={`/apps/${encodeURIComponent(a.slug)}`}
          className={({ isActive }) => `${place} ${isActive ? here : 'font-medium hover:bg-muted'}`}
        >
          {a.name}
        </NavLink>
      ))}
    </div>
  );
}
