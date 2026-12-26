import { useState } from 'react';
import { Link, NavLink, Navigate, useParams } from 'react-router';
import { useAtom } from 'jotai';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ComponentType } from 'react';
import type { Me } from '../lib/types';
import type { IconName } from '../shell/icons';
import { errorText, langAtom, useT } from '../lib/i18n';
import type { Key } from '../lib/i18n';
import { Preferences } from '../preferences/Preferences';
import { Connectors, useAttention } from '../connectors/Connectors';
import { Security } from '../security/Security';
import { Archive } from '../archive/Archive';
import { initials } from '../shell/Account';
import { renews, share, usePlan } from './plan';
import { isLook, lookAtom, looks, themeAtom, type Look, type Theme } from '../lib/theme';
import { Icon } from '../shell/icons';
import { usePlatform, type Place } from '../lib/platform';
import { request } from '../lib/api';
import { wide } from '../lib/screen';
import { settingsPath } from './path';
import { Loading, Page, card } from '../ui';
import { Members, roleKey } from './Members';

/** of is the place a part belongs to: a platform without it does not have the part either. */
type Section = { id: string; icon: IconName; label: Key; group: Key | ''; Page: ComponentType<{ me: Me }>; of?: Place };

/** sections are the parts of the settings, in the order and groups the left side lists them. */
const sections: Section[] = [
  { id: 'general', icon: 'sliders', label: 'settings.general', group: '', Page: General },
  { id: 'notifications', icon: 'bell', label: 'settings.notifications', group: '', Page: Notifications },
  { id: 'members', icon: 'users', label: 'settings.members', group: '', Page: Members },
  { id: 'usage', icon: 'gauge', label: 'settings.usage', group: '', Page: Usage, of: 'assistant' },
  { id: 'instructions', icon: 'note', label: 'settings.instructions', group: 'settings.how', Page: Preferences, of: 'assistant' },
  { id: 'connectors', icon: 'plug', label: 'shell.connectors', group: 'settings.uses', Page: () => <Connectors />, of: 'assistant' },
  { id: 'security', icon: 'key', label: 'shell.security', group: 'settings.data', Page: () => <Security /> },
  { id: 'archive', icon: 'archive', label: 'archive.title', group: 'settings.data', Page: () => <Archive />, of: 'assistant' },
];

/**
 * Settings is one window for everything about the person and their
 * assistant, laid out like the administration: the parts on the left, one at
 * a time on the right, the part in the address (/settings/:part). On a phone
 * the list is the page until a part is chosen.
 */
export function Settings({ me }: { me: Me }) {
  const t = useT();
  const { part } = useParams();
  const [q, setQ] = useState('');
  const attention = useAttention();
  const platform = usePlatform();
  // Members is a team's: a personal workspace has nobody else in it.
  const mine = sections.filter((s) => (s.id !== 'members' || me.workspace_type === 'team') && (!s.of || platform.has(s.of)));
  const current = mine.find((s) => s.id === part);
  if (part && !current) return <Navigate to={settingsPath('general')} replace />;
  const shown = mine.filter((s) => !q.trim() || t(s.label).toLowerCase().includes(q.trim().toLowerCase()));
  const groups = [...new Set(shown.map((s) => s.group))];
  const Page = current?.Page;
  return (
    <div className="flex h-full flex-col bg-page md:flex-row">
      <nav
        aria-label={t('settings.title')}
        className={`shrink-0 flex-col gap-1 overflow-y-auto p-4 md:flex md:w-80 md:py-6 md:pr-0 md:pl-6 ${current ? 'hidden' : 'flex'}`}
      >
        <Link to={platform.home} className="flex items-center gap-2 rounded-xl px-3 py-2 text-ink-muted hover:bg-muted hover:text-ink md:hidden">
          <Icon name="back" className="size-[18px]" />
          {t('admin.back')}
        </Link>
        <label className="mt-1 flex min-h-11 items-center gap-2 rounded-xl border border-line-strong bg-card px-3 focus-within:border-link">
          <Icon name="search" className="size-[18px] text-ink-subtle" />
          <input
            type="search"
            aria-label={t('shell.search')}
            placeholder={t('shell.search')}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            className="min-w-0 flex-1 bg-transparent outline-none placeholder:text-ink-subtle"
          />
        </label>
        <div className="flex items-center gap-3 px-3 py-4">
          <span aria-hidden className="grid size-11 shrink-0 place-items-center rounded-full bg-accent font-semibold text-link">
            {initials(me)}
          </span>
          <span className="min-w-0">
            <span className="block truncate font-semibold">{me.name || me.email}</span>
            <span className="block truncate text-sm text-ink-muted">
              {me.workspace_type === 'personal'
                ? t('shell.personal')
                : `${me.workspace_name} · ${t(roleKey[me.is_root ? 'owner' : me.is_admin ? 'admin' : 'member'])}`}
            </span>
          </span>
        </div>
        {groups.map((g) => (
          <section key={g} className="mb-2">
            {g !== '' && <h2 className="px-3 pt-2 pb-1 font-sans text-sm font-medium text-ink-subtle">{t(g)}</h2>}
            <ul>
              {shown
                .filter((s) => s.group === g)
                .map((s) => (
                  <li key={s.id}>
                    <NavLink
                      to={settingsPath(s.id)}
                      className={({ isActive }) =>
                        `flex w-full items-center gap-3 rounded-pin px-3 py-2.5 ${isActive ? 'bg-accent font-semibold text-link' : 'hover:bg-muted'}`
                      }
                    >
                      <Icon name={s.icon} className="size-[18px]" />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate">{t(s.label)}</span>
                        {s.id === 'connectors' && attention > 0 && <span className="block truncate text-xs text-warn">{t('connectors.needsSignIn')}</span>}
                      </span>
                      {s.id === 'connectors' && attention > 0 && (
                        <span aria-hidden className="grid size-5 place-items-center rounded-full bg-highlight text-xs font-bold text-[#17181c]">
                          !
                        </span>
                      )}
                    </NavLink>
                  </li>
                ))}
            </ul>
          </section>
        ))}
        {me.administers && (
          <Link to="/admin" className="mt-auto flex items-center gap-3 rounded-pin px-3 py-2.5 hover:bg-muted">
            <Icon name="shield" className="size-[18px] text-ink-muted" />
            {t('shell.admin')}
          </Link>
        )}
      </nav>
      {Page ? (
        <main className="flex min-h-0 flex-1 flex-col bg-page">
          <Link to="/settings" className="flex items-center gap-2 px-3 py-2 text-ink-muted md:hidden">
            <Icon name="back" className="size-[18px]" />
            {t('settings.title')}
          </Link>
          <div className="min-h-0 flex-1 overflow-hidden">
            <Page me={me} />
          </div>
        </main>
      ) : wide() ? (
        <Navigate to={settingsPath('general')} replace />
      ) : null}
    </div>
  );
}

const select = 'rounded-xl border border-line-strong bg-card px-3 py-2';

/** General is who is signed in and how the screen looks. */
function General({ me }: { me: Me }) {
  const t = useT();
  const [theme, setTheme] = useAtom(themeAtom);
  const [own, setOwn] = useAtom(lookAtom);
  const platform = usePlatform();
  const worn = isLook(own) ? own : isLook(platform.look) ? platform.look : 'bold';
  const [lang, setLang] = useAtom(langAtom);
  return (
    <Page title={t('settings.general')}>
      <section className={card} aria-label={t('shell.account')}>
        <dl className="grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[10rem_1fr]">
          <dt className="text-ink-muted">{t('settings.name')}</dt>
          <dd>{me.name || '—'}</dd>
          <dt className="text-ink-muted">{t('settings.email')}</dt>
          <dd className="break-all">{me.email}</dd>
          <dt className="text-ink-muted">{t('shell.workspace')}</dt>
          <dd>{me.workspace_type === 'personal' ? t('shell.personal') : me.workspace_name}</dd>
        </dl>
      </section>
      <section className={card} aria-label={t('settings.look')}>
        <fieldset>
          <legend>{t('settings.design')}</legend>
          <div className="mt-2 grid gap-3 sm:grid-cols-2">
            {looks.map((l) => (
              <label
                key={l}
                className="cursor-pointer rounded-2xl border border-line-strong p-3 has-checked:border-link has-checked:ring-1 has-checked:ring-link"
              >
                <Sample look={l} />
                <span className="mt-2 flex items-center gap-2 font-medium">
                  <input type="radio" name="look" className="size-5 accent-primary" checked={worn === l} onChange={() => setOwn(l)} />
                  {t(`settings.design.${l}`)}
                </span>
              </label>
            ))}
          </div>
          {own !== '' && (
            <button type="button" className="mt-2 text-sm text-link underline" onClick={() => setOwn('')}>
              {t('settings.designPlatform')}
            </button>
          )}
        </fieldset>
        <label className="flex flex-wrap items-center justify-between gap-3">
          <span>{t('settings.theme')}</span>
          <select className={select} value={theme} onChange={(e) => setTheme(e.target.value as Theme)}>
            <option value="system">{t('settings.themeSystem')}</option>
            <option value="light">{t('settings.themeLight')}</option>
            <option value="dark">{t('settings.themeDark')}</option>
          </select>
        </label>
        <label className="flex flex-wrap items-center justify-between gap-3">
          <span>{t('settings.language')}</span>
          <select className={select} value={lang} onChange={(e) => setLang(e.target.value as typeof lang)}>
            <option value="mn">Монгол</option>
            <option value="en">English</option>
          </select>
        </label>
      </section>
    </Page>
  );
}

/** Sample is a look in small: its band, a card and its button, in its own colours whatever the page wears. */
function Sample({ look }: { look: Look }) {
  const bold = look === 'bold';
  return (
    <svg viewBox="0 0 160 72" aria-hidden className="w-full rounded-lg">
      <rect width="160" height="72" fill={bold ? '#f6f7f9' : '#f5f7fc'} />
      {!bold && <circle cx="150" cy="4" r="36" fill="#e58a00" opacity=".16" />}
      {!bold && <circle cx="4" cy="66" r="34" fill="#1869eb" opacity=".16" />}
      <rect
        width={bold ? 160 : 148}
        height="14"
        x={bold ? 0 : 6}
        y={bold ? 0 : 5}
        rx={bold ? 0 : 5}
        fill={bold ? '#0a43e0' : '#fff'}
        stroke={bold ? 'none' : '#e3e8f3'}
      />
      <path
        d={
          bold
            ? 'M28 24h104a7 7 0 0 1 7 7v27a7 7 0 0 1-7 7H22V31a7 7 0 0 1 6-7Z'
            : 'M29 26h102a7 7 0 0 1 7 7v25a7 7 0 0 1-7 7H29a7 7 0 0 1-7-7V33a7 7 0 0 1 7-7Z'
        }
        fill="#fff"
        stroke={bold ? '#dee0e5' : '#e3e8f3'}
      />
      <rect x="31" y="33" width="56" height="6" rx="3" fill={bold ? '#17181c' : '#0f1a4a'} />
      <rect x="31" y="44" width="40" height="4" rx="2" fill={bold ? '#585c66' : '#5f6989'} />
      <rect x="98" y="47" width="32" height="11" rx={bold ? 4 : 5} fill={bold ? '#0a43e0' : '#1869eb'} />
    </svg>
  );
}

type Kind = { kind: string; app: string; title: string; send_email: boolean; muted: boolean };

/** Notifications is which kinds of message also come by e-mail. */
function Notifications() {
  const t = useT();
  const client = useQueryClient();
  const key = ['email-kinds'];
  const list = useQuery({ queryKey: key, queryFn: () => request<{ kinds: Kind[] }>('GET', '/me/notifications/email-kinds') });
  const mute = useMutation({
    mutationFn: (k: Kind) => request(k.muted ? 'DELETE' : 'PUT', `/me/notifications/email-mutes/${encodeURIComponent(k.kind)}`),
    onSuccess: () => void client.invalidateQueries({ queryKey: key }),
  });
  const kinds = (list.data?.kinds ?? []).filter((k) => k.send_email);
  return (
    <Page title={t('settings.notifications')} hint={t('settings.notificationsHint')}>
      <section className={card} aria-label={t('settings.notifications')}>
        {list.isLoading && <Loading />}
        {(list.error ?? mute.error) && <p className="text-sm text-danger">{errorText(t, list.error ?? mute.error)}</p>}
        {list.isSuccess && kinds.length === 0 && <p className="text-sm text-ink-subtle">{t('settings.notificationsEmpty')}</p>}
        {kinds.map((k) => (
          <label key={k.kind} className="flex items-center justify-between gap-3 border-b border-line py-2 last:border-0">
            <span className="min-w-0">
              <span className="block truncate">{k.title || k.kind}</span>
              <span className="block truncate text-xs text-ink-subtle">{k.app}</span>
            </span>
            <input type="checkbox" className="size-5 accent-primary" checked={!k.muted} disabled={mute.isPending} onChange={() => mute.mutate(k)} />
          </label>
        ))}
      </section>
    </Page>
  );
}

/** metric names a limit; one this screen does not know keeps its own name. */
const metric = (t: ReturnType<typeof useT>, m: string) => (m === 'users' || m === 'storage_mb' || m === 'ai_calls' ? t(`usage.${m}`) : m);

/** Usage is where the workspace stands against its limits this month. */
function Usage() {
  const t = useT();
  const plan = usePlan();
  return (
    <Page title={t('settings.usage')} hint={t('settings.usageHint', { date: renews() })}>
      <section className={card} aria-label={t('settings.usage')}>
        {plan.isLoading && <Loading />}
        {plan.error && <p className="text-sm text-danger">{errorText(t, plan.error)}</p>}
        {plan.data?.limits.map((l) => {
          const part = share(l);
          return (
            <div key={l.metric} className="space-y-1.5 border-b border-line py-2 last:border-0">
              <div className="flex items-baseline justify-between gap-3">
                <span>{metric(t, l.metric)}</span>
                <span className="text-sm text-ink-muted tabular-nums">{l.max === null ? `${l.used}` : `${l.used} / ${l.max}`}</span>
              </div>
              {part !== null && (
                <div
                  className="h-2.5 overflow-hidden rounded-full bg-muted"
                  role="progressbar"
                  aria-label={metric(t, l.metric)}
                  aria-valuenow={part}
                  aria-valuemin={0}
                  aria-valuemax={100}
                >
                  <div className={`h-full rounded-full ${part >= 90 ? 'bg-danger' : 'bg-primary'}`} style={{ width: `${part}%` }} />
                </div>
              )}
            </div>
          );
        })}
      </section>
    </Page>
  );
}
