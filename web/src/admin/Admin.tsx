import { useState } from 'react';
import { Link, useSearchParams } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { useT } from '../lib/i18n';
import { ApiError, request } from '../lib/api';
import { Failure, pill, risky, row, useAct } from '../ui';
import { Reason } from './parts';
import { Credentials, Settings } from './Settings';
import { Store } from './Store';
import { Icon } from '../shell/icons';

type Admin = { id: string; email: string; name: string };
type Workspace = {
  id: string;
  name: string;
  slug: string;
  root: boolean;
  members: number;
  suspended_at: string | null;
  suspension_reason: string;
  scheduled_for_deletion: boolean;
};
type Person = {
  id: string;
  email: string;
  name: string;
  active: boolean;
  is_admin: boolean;
};

// Closed by its founder's deletion alone, with the reason the platform writes
// for that: an administrator may still suspend it, and has nothing to lift.
const closedByFounder = (w: Workspace) => w.scheduled_for_deletion && ['', 'deleted by its founder'].includes(w.suspension_reason);

const sections = [
  ['admins', 'shield', 'admin.admins', Admins],
  ['workspaces', 'building', 'admin.workspaces', Workspaces],
  ['people', 'users', 'admin.users', People],
  ['store', 'store', 'admin.store', Store],
  ['settings', 'sliders', 'admin.settings', Settings],
  ['keys', 'key', 'admin.credentials', Credentials],
] as const;

/**
 * Admin is the deployment administrator's screen, laid out like a settings
 * window: the parts on the left, one at a time on the right. The part shown
 * is in the address (?part=), so a reload or a shared link lands on it.
 */
export function Admin() {
  const t = useT();
  const [params, setParams] = useSearchParams();
  const current = sections.find(([id]) => id === params.get('part')) ?? sections[0];
  const Part = current[3];
  // The administration's own gate: a password alone, or a sign-in a working
  // day old, is turned away before any part loads.
  const gate = useQuery({
    queryKey: ['admin-gate'],
    queryFn: () => request<{ admins: Admin[] }>('GET', '/admin/admins'),
    retry: false,
  });
  const code = gate.error instanceof ApiError ? gate.error.code : '';
  return (
    <div className="flex h-full flex-col bg-page md:flex-row">
      <nav aria-label={t('admin.title')} className="flex shrink-0 flex-col gap-1 p-4 pb-0 md:w-80 md:py-6 md:pr-0 md:pl-6">
        <Link to="/" className="flex items-center gap-2 rounded-xl px-3 py-2 text-ink-muted hover:bg-muted hover:text-ink md:hidden">
          <Icon name="back" className="size-[18px]" />
          {t('admin.back')}
        </Link>
        <h1 className="px-3 pt-1 pb-3 text-2xl font-extrabold tracking-tight">{t('admin.title')}</h1>
        <ul className="flex gap-1 overflow-x-auto pb-1 md:flex-col md:overflow-visible">
          {sections.map(([id, icon, label]) => (
            <li key={id} className="shrink-0">
              <button
                type="button"
                aria-current={id === current[0] ? 'page' : undefined}
                onClick={() => setParams({ part: id })}
                className={`flex w-full items-center gap-3 rounded-pin px-3 py-2.5 text-left whitespace-nowrap ${
                  id === current[0] ? 'bg-accent font-semibold text-link' : 'hover:bg-muted'
                }`}
              >
                <Icon name={icon} className="size-[18px]" />
                {t(label)}
              </button>
            </li>
          ))}
        </ul>
      </nav>
      <main className="min-h-0 flex-1 overflow-y-auto">
        <div className="max-w-5xl p-4 md:p-8">
          {code === 'second_factor_required' ? (
            <div role="alert" className="space-y-3 rounded-card border border-highlight bg-warn-soft p-5">
              <p>{t('admin.secondFactor')}</p>
              <Link to="/settings/security" className="inline-block rounded-xl bg-primary px-4 py-2 text-sm font-semibold text-white hover:bg-primary-strong">
                {t('admin.secondFactorAction')}
              </Link>
            </div>
          ) : code === 'fresh_sign_in_required' ? (
            <p role="alert" className="rounded-card border border-highlight bg-warn-soft p-5">
              {t('admin.signInAgain')}
            </p>
          ) : (
            <Part />
          )}
        </div>
      </main>
    </div>
  );
}

function Admins() {
  const t = useT();
  const [email, setEmail] = useState('');
  const list = useQuery({
    queryKey: ['admins'],
    queryFn: () => request<{ admins: Admin[] }>('GET', '/admin/admins'),
  });
  const act = useAct(['admins', 'people']);
  return (
    <section className="rounded-card border border-line bg-card p-5">
      <h2 className="mb-2 text-xl font-extrabold tracking-tight">{t('admin.admins')}</h2>
      <ul>
        {list.data?.admins.map((a) => (
          <li key={a.id} className={row}>
            <span className="min-w-0 flex-1 truncate">
              {a.name || a.email} <span className="text-ink-subtle">· {a.email}</span>
            </span>
            <button type="button" className={risky} disabled={act.isPending} onClick={() => act.mutate({ method: 'DELETE', path: `/admin/admins/${a.id}` })}>
              {t('admin.revoke')}
            </button>
          </li>
        ))}
      </ul>
      <form
        className="mt-3 flex gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          act.mutate(
            {
              method: 'POST',
              path: '/admin/admins',
              body: { email: email.trim() },
            },
            { onSuccess: () => setEmail('') },
          );
        }}
      >
        <input
          type="email"
          aria-label={t('signin.email')}
          placeholder="name@example.mn"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          className="min-w-0 flex-1 rounded-xl border border-line-strong bg-card px-3 py-2"
        />
        <button type="submit" className={pill} disabled={!email.includes('@') || act.isPending}>
          {t('admin.grant')}
        </button>
      </form>
      <Failure error={act.error} />
    </section>
  );
}

function Workspaces() {
  const t = useT();
  const [q, setQ] = useState('');
  const list = useQuery({
    queryKey: ['workspaces-admin', q],
    queryFn: () => request<{ workspaces: Workspace[] }>('GET', `/admin/workspaces?q=${encodeURIComponent(q)}`),
  });
  const act = useAct(['workspaces-admin']);
  return (
    <section className="rounded-card border border-line bg-card p-5">
      <h2 className="mb-2 text-xl font-extrabold tracking-tight">{t('admin.workspaces')}</h2>
      <input
        type="search"
        aria-label={t('admin.search')}
        placeholder={t('admin.search')}
        value={q}
        onChange={(e) => setQ(e.target.value)}
        className="mb-2 w-full rounded-xl border border-line-strong bg-card px-3 py-2"
      />
      <ul>
        {list.data?.workspaces.map((w) => (
          <li key={w.id} className={row}>
            <span className="min-w-0 flex-1">
              <span className="font-medium">{w.name}</span>{' '}
              <span className="text-sm text-ink-subtle">
                · {t('admin.members', { count: String(w.members) })} ·{' '}
                {w.suspended_at ? <span className="text-danger">{t('admin.suspended')}</span> : t('admin.active')}
              </span>
            </span>
            {w.root ? null : w.suspended_at && !closedByFounder(w) ? (
              <button
                type="button"
                className={pill}
                disabled={act.isPending}
                onClick={() =>
                  act.mutate({
                    method: 'DELETE',
                    path: `/admin/workspaces/${w.id}/suspension`,
                  })
                }
              >
                {t('admin.resume')}
              </button>
            ) : (
              <Reason
                label={t('admin.suspend')}
                onSubmit={(reason) =>
                  act.mutate({
                    method: 'POST',
                    path: `/admin/workspaces/${w.id}/suspension`,
                    body: { reason },
                  })
                }
              />
            )}
          </li>
        ))}
      </ul>
      <Failure error={act.error} />
    </section>
  );
}

function People() {
  const t = useT();
  const [q, setQ] = useState('');
  const list = useQuery({
    queryKey: ['people', q],
    queryFn: () => request<{ users: Person[] }>('POST', '/admin/users/search', { q }),
    enabled: q.trim().length >= 2,
  });
  const act = useAct(['people']);
  return (
    <section className="rounded-card border border-line bg-card p-5">
      <h2 className="mb-2 text-xl font-extrabold tracking-tight">{t('admin.users')}</h2>
      <input
        type="search"
        aria-label={t('admin.search')}
        placeholder={t('admin.search')}
        value={q}
        onChange={(e) => setQ(e.target.value)}
        className="mb-2 w-full rounded-xl border border-line-strong bg-card px-3 py-2"
      />
      <ul>
        {list.data?.users.map((p) => (
          <li key={p.id} className={row}>
            <span className="min-w-0 flex-1 truncate">
              {p.name || p.email} <span className="text-sm text-ink-subtle">· {p.email} · </span>
              <span className={`text-sm ${p.active ? 'text-success' : 'text-danger'}`}>{p.active ? t('admin.active') : t('admin.locked')}</span>
            </span>
            {p.active ? (
              <Reason
                label={t('admin.lock')}
                onSubmit={(reason) =>
                  act.mutate({
                    method: 'POST',
                    path: `/admin/users/${p.id}/lock`,
                    body: { reason },
                  })
                }
              />
            ) : (
              <button
                type="button"
                className={pill}
                disabled={act.isPending}
                onClick={() =>
                  act.mutate({
                    method: 'DELETE',
                    path: `/admin/users/${p.id}/lock`,
                  })
                }
              >
                {t('admin.unlock')}
              </button>
            )}
          </li>
        ))}
      </ul>
      <Failure error={act.error} />
    </section>
  );
}
