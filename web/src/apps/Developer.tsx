import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useAtomValue } from 'jotai';
import type { Me, Scope } from '../lib/types';
import { errorText, langAtom, useT } from '../lib/i18n';
import { ApiError, request } from '../lib/api';
import { ForEverybody } from './Apps';
import { SandboxKeys } from './SandboxKeys';

type Client = {
  client_id: string;
  client_name: string;
  client_uri?: string;
  client_type: string;
  redirect_uris: string[];
  scopes: string[];
  client_secret?: string;
};
type Vocabulary = { scopes: Scope[] };
type Endpoints = Record<string, string>;

const field = 'w-full rounded-xl border border-line-strong bg-card px-3 py-2 outline-none focus:border-link';
const small = 'rounded-lg border border-line-strong px-2.5 py-1 text-sm hover:bg-muted disabled:opacity-40';

/**
 * Developer is where anybody registers an app in the workspace they are in
 * (their own one always; a team's with its permission): a sign-in client
 * the platform knows by id, its redirect addresses and the scopes it may ask
 * for. The platform keeps the registration and the consent, never the code.
 */
export function Developer({ me }: { me: Me }) {
  const t = useT();
  const lang = useAtomValue(langAtom);
  const client = useQueryClient();
  const list = useQuery({
    queryKey: ['clients'],
    queryFn: () => request<Client[]>('GET', '/oauth-clients/'),
    retry: false,
  });
  const vocabulary = useQuery({
    queryKey: ['scopes'],
    queryFn: () => request<Vocabulary>('GET', '/oauth-clients/scopes'),
    retry: false,
  });
  const endpoints = useQuery({
    queryKey: ['endpoints'],
    queryFn: () => request<Endpoints>('GET', '/oauth-clients/endpoints'),
    retry: false,
  });
  const [secret, setSecret] = useState<{ id: string; secret: string } | null>(null);
  const done = (c?: Client) => {
    if (c?.client_secret) setSecret({ id: c.client_id, secret: c.client_secret });
    void client.invalidateQueries({ queryKey: ['clients'] });
  };
  const act = useMutation({
    mutationFn: ({ method, path, body }: { method: string; path: string; body?: unknown }) => request<Client | undefined>(method, path, body),
    onSuccess: done,
  });

  const [name, setName] = useState('');
  const [home, setHome] = useState('');
  const [redirects, setRedirects] = useState('');
  const [kind, setKind] = useState<'confidential' | 'public'>('confidential');
  const [scopes, setScopes] = useState<string[]>(['openid', 'profile', 'email']);
  const create = (e: React.FormEvent) => {
    e.preventDefault();
    act.mutate(
      {
        method: 'POST',
        path: '/oauth-clients/',
        body: {
          client_name: name.trim(),
          client_uri: home.trim(),
          client_type: kind,
          redirect_uris: redirects
            .split('\n')
            .map((s) => s.trim())
            .filter(Boolean),
          grant_types: ['authorization_code', 'refresh_token'],
          scopes,
        },
      },
      { onSuccess: () => (setName(''), setHome(''), setRedirects('')) },
    );
  };

  if (list.error instanceof ApiError && list.error.status === 403) {
    return (
      <Page>
        <p className="text-ink-muted">{t('dev.forbidden')}</p>
        <SandboxKeys />
      </Page>
    );
  }
  return (
    <Page>
      {secret && (
        <div role="status" className="rounded-2xl border border-primary bg-accent p-4 text-sm">
          <p className="font-semibold">{t('dev.secretOnce')}</p>
          <p className="mt-2 break-all font-mono">client_id: {secret.id}</p>
          <p className="break-all font-mono">client_secret: {secret.secret}</p>
          <button type="button" className={`${small} mt-2`} onClick={() => setSecret(null)}>
            {t('dev.saved')}
          </button>
        </div>
      )}
      {act.error && (
        <p role="alert" className="text-sm text-danger">
          {act.error instanceof ApiError ? act.error.message : errorText(t, act.error)}
        </p>
      )}

      <section className="rounded-card border border-line bg-card p-5" aria-labelledby="dev-list">
        <h2 id="dev-list" className="text-lg font-extrabold tracking-tight">
          {t('dev.apps')}
        </h2>
        {list.isSuccess && list.data.length === 0 && <p className="py-3 text-sm text-ink-subtle">{t('dev.empty')}</p>}
        {list.data?.map((c) => (
          <div key={c.client_id} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line py-3 last:border-0">
            <div className="min-w-0 flex-1">
              <p className="truncate font-medium">{c.client_name}</p>
              <p className="break-all font-mono text-xs text-ink-muted">{c.client_id}</p>
              <p className="break-all text-xs text-ink-subtle">{c.redirect_uris.join(' · ')}</p>
            </div>
            {me.workspace_type === 'team' && me.is_admin && <ForEverybody client={c.client_id} scopes={c.scopes} />}
            {c.client_type === 'confidential' && (
              <button
                type="button"
                className={small}
                disabled={act.isPending}
                onClick={() =>
                  window.confirm(t('dev.rotateConfirm')) &&
                  act.mutate({
                    method: 'POST',
                    path: `/oauth-clients/${encodeURIComponent(c.client_id)}/rotate-secret`,
                  })
                }
              >
                {t('dev.rotate')}
              </button>
            )}
            <button
              type="button"
              className={small}
              disabled={act.isPending}
              onClick={() =>
                window.confirm(t('dev.deleteConfirm', { name: c.client_name })) &&
                act.mutate({
                  method: 'DELETE',
                  path: `/oauth-clients/${encodeURIComponent(c.client_id)}`,
                })
              }
            >
              {t('dev.delete')}
            </button>
          </div>
        ))}
      </section>

      <form onSubmit={create} className="space-y-3 rounded-card border border-line bg-card p-5" aria-labelledby="dev-new">
        <h2 id="dev-new" className="text-lg font-extrabold tracking-tight">
          {t('dev.new')}
        </h2>
        <label className="block text-sm">
          {t('dev.name')}
          <input required maxLength={200} value={name} onChange={(e) => setName(e.target.value)} className={`${field} mt-1`} />
        </label>
        <label className="block text-sm">
          {t('dev.home')}
          <input type="url" value={home} onChange={(e) => setHome(e.target.value)} placeholder="https://example.mn" className={`${field} mt-1`} />
        </label>
        <label className="block text-sm">
          {t('dev.redirects')}
          <textarea
            required
            rows={2}
            value={redirects}
            onChange={(e) => setRedirects(e.target.value)}
            placeholder="https://example.mn/callback"
            className={`${field} mt-1`}
          />
          <span className="mt-1 block text-xs text-ink-subtle">{t('dev.redirectsHint')}</span>
        </label>
        <fieldset className="text-sm">
          <legend>{t('dev.kind')}</legend>
          <label className="mr-4 inline-flex items-center gap-2">
            <input type="radio" name="kind" checked={kind === 'confidential'} onChange={() => setKind('confidential')} /> {t('dev.server')}
          </label>
          <label className="inline-flex items-center gap-2">
            <input type="radio" name="kind" checked={kind === 'public'} onChange={() => setKind('public')} /> {t('dev.browser')}
          </label>
        </fieldset>
        <fieldset className="text-sm">
          <legend>{t('dev.scopes')}</legend>
          <div className="mt-1 grid gap-1 sm:grid-cols-2">
            {vocabulary.data?.scopes.map((s) => (
              <label key={s.name} className="inline-flex items-start gap-2">
                <input
                  type="checkbox"
                  className="mt-1"
                  checked={scopes.includes(s.name)}
                  onChange={(e) => setScopes((all) => (e.target.checked ? [...all, s.name] : all.filter((x) => x !== s.name)))}
                />
                <span>
                  <span className="font-mono">{s.name}</span> — {lang === 'mn' ? s.description_mn || s.description : s.description}
                </span>
              </label>
            ))}
          </div>
        </fieldset>
        <button
          type="submit"
          disabled={act.isPending}
          className="rounded-xl bg-primary px-4 py-2.5 font-semibold text-white hover:bg-primary-strong disabled:opacity-50"
        >
          {t('dev.register')}
        </button>
      </form>

      <SandboxKeys />

      {endpoints.data && (
        <section className="rounded-card border border-line bg-card p-5 text-sm" aria-labelledby="dev-endpoints">
          <h2 id="dev-endpoints" className="text-lg font-extrabold tracking-tight">
            {t('dev.endpoints')}
          </h2>
          <dl className="mt-2 space-y-1">
            {Object.entries(endpoints.data).map(([k, v]) => (
              <div key={k}>
                <dt className="text-ink-muted">{k}</dt>
                <dd className="break-all font-mono text-xs">{v}</dd>
              </div>
            ))}
            <div>
              <dt className="text-ink-muted">{t('dev.sdk')}</dt>
              <dd className="break-all font-mono text-xs">{`${window.location.origin}/app-sdk.js`}</dd>
            </div>
          </dl>
        </section>
      )}
    </Page>
  );
}

function Page({ children }: { children: React.ReactNode }) {
  const t = useT();
  return (
    <div className="h-full overflow-y-auto">
      <div className="max-w-4xl space-y-6 p-4 md:p-8">
        <header>
          <h1 className="text-3xl font-extrabold tracking-tight">{t('dev.title')}</h1>
          <p className="text-sm text-ink-muted">{t('dev.hint')}</p>
        </header>
        {children}
      </div>
    </div>
  );
}
