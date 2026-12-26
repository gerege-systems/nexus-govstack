import { Link } from 'react-router';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useAtomValue } from 'jotai';
import type { Grant, Me, StoreApp } from '../lib/types';
import { errorText, langAtom, scopeTitle, useT } from '../lib/i18n';
import { Failure, Loading, pill, risky, useAct } from '../ui';
import { request } from '../lib/api';

type Entry = StoreApp & { store: 'me' | 'workspace' };

const row = 'flex items-center gap-3 border-b border-line py-3 last:border-0';
const grid = 'mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3';
const tile = 'flex flex-wrap content-start items-start gap-3 rounded-card border border-line bg-card p-5';

/**
 * Apps is where a person finds what the platform can do beside chat: the apps
 * they have (opened in a tab here or on their own site), the ones they can add,
 * and the applications they let in and can take back. A person adds an app
 * for themselves; a team's apps are its administrator's to add. The building
 * blocks are the same list on a page of their own (blocks).
 */
export function Apps({ me, blocks = false }: { me: Me; blocks?: boolean }) {
  const t = useT();
  const team = me.workspace_type === 'team';
  const mine = useQuery({
    queryKey: ['apps', 'me'],
    queryFn: () => request<StoreApp[]>('GET', '/me/apps'),
  });
  const theirs = useQuery({
    queryKey: ['apps', 'workspace'],
    queryFn: () => request<StoreApp[]>('GET', '/catalog/apps'),
    enabled: team,
  });
  const act = useAct(['apps']);
  const entries: Entry[] = [
    ...(mine.data ?? []).map((a) => ({ ...a, store: 'me' as const })),
    ...(theirs.data ?? []).map((a) => ({ ...a, store: 'workspace' as const })),
  ].filter((a) => !!a.manifest?.block === blocks);
  const words = blocks ? 'blocks' : 'apps';
  const have = entries.filter((a) => a.installed && a.enabled);
  const add = entries.filter((a) => !a.installed);
  const loading = mine.isLoading || (team && theirs.isLoading);
  const failed = mine.error ?? theirs.error;

  const install = (a: Entry) =>
    act.mutate({
      method: 'POST',
      path: a.store === 'me' ? `/me/apps/${encodeURIComponent(a.slug)}/install` : `/workspace/apps/${encodeURIComponent(a.slug)}/install`,
    });
  const remove = (a: Entry) => {
    if (!window.confirm(t('apps.removeConfirm', { name: a.name }))) return;
    act.mutate({
      method: 'DELETE',
      path: `/me/apps/${encodeURIComponent(a.slug)}`,
    });
  };

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-6xl space-y-8 p-4 md:p-8">
        <header>
          <h1 className="text-3xl font-extrabold tracking-tight">{t(`${words}.title`)}</h1>
          {blocks && <p className="mt-1 text-ink-muted">{t('blocks.lede')}</p>}
        </header>
        <Failure error={failed ?? act.error} />

        <section aria-labelledby="apps-have">
          <h2 id="apps-have" className="text-xl font-extrabold tracking-tight">
            {t(`${words}.have`)}
          </h2>
          {loading && <Loading className="py-3 text-sm" />}
          {!loading && have.length === 0 && <p className="py-3 text-sm text-ink-subtle">{t(`${words}.haveEmpty`)}</p>}
          <div className={grid}>
            {have.map((a) => (
              <div key={a.store + a.id} className={tile}>
                <Icon app={a} />
                <Text app={a} />
                <Open app={a} />
                {a.store === 'workspace' && me.is_admin && a.manifest?.external?.sso_client_id && (
                  <ForEverybody client={a.manifest.external.sso_client_id} scopes={a.manifest.external.scopes ?? ['openid']} />
                )}
                {a.store === 'me' && !a.core && (
                  <button type="button" className={risky} disabled={act.isPending} onClick={() => remove(a)}>
                    {t('apps.remove')}
                  </button>
                )}
              </div>
            ))}
          </div>
        </section>

        <section aria-labelledby="apps-add">
          <h2 id="apps-add" className="text-xl font-extrabold tracking-tight">
            {t('apps.add')}
          </h2>
          {!loading && add.length === 0 && <p className="py-3 text-sm text-ink-subtle">{t(`${words}.addEmpty`)}</p>}
          <div className={grid}>
            {add.map((a) => (
              <div key={a.store + a.id} className={tile}>
                <Icon app={a} />
                <Text app={a} />
                {a.store === 'me' || me.is_admin ? (
                  <button type="button" className={pill} disabled={act.isPending} onClick={() => install(a)}>
                    {t('apps.install')}
                  </button>
                ) : (
                  <span className="shrink-0 text-sm text-ink-subtle">{t('apps.askAdmin')}</span>
                )}
              </div>
            ))}
          </div>
        </section>

        {!blocks && team && me.is_admin && <Everybody />}
        {!blocks && <Grants />}
      </div>
    </div>
  );
}

function Icon({ app }: { app: StoreApp }) {
  if (app.icon_url) return <img src={app.icon_url} alt="" className="size-12 shrink-0 rounded-pin" />;
  return (
    <span aria-hidden className="grid size-12 shrink-0 place-items-center rounded-pin bg-accent font-head text-xl font-extrabold text-link">
      {app.name.slice(0, 1)}
    </span>
  );
}

function Text({ app }: { app: StoreApp }) {
  const t = useT();
  return (
    <div className="min-w-0 flex-1 basis-3/5">
      <p className="truncate font-head text-lg font-extrabold">{app.name}</p>
      {app.description && <p className="mt-1 line-clamp-3 text-ink-muted">{app.description}</p>}
      {app.manifest?.external?.mcp_url && <p className="text-xs text-ink-subtle">{t('apps.tools')}</p>}
    </div>
  );
}

/** Open is an app's way in: a tab here for a framed app, its own site otherwise. */
function Open({ app }: { app: StoreApp }) {
  const t = useT();
  const external = app.manifest?.external;
  if (!external?.launch_url) return null;
  const cls = 'shrink-0 rounded-xl bg-primary px-3.5 py-1.5 text-sm font-semibold text-white hover:bg-primary-strong';
  if (external.embed === 'iframe') {
    return (
      <Link to={`/apps/${encodeURIComponent(app.slug)}`} className={cls}>
        {t('apps.open')}
      </Link>
    );
  }
  return (
    <a href={external.launch_url} target="_blank" rel="noopener noreferrer" className={cls}>
      {t('apps.open')} ↗
    </a>
  );
}

/**
 * ForEverybody is a team administrator's consent for every member (Entra's
 * admin consent): the members are not asked again for what it covers.
 */
export function ForEverybody({ client, scopes }: { client: string; scopes: string[] }) {
  const t = useT();
  const queries = useQueryClient();
  const allow = useMutation({
    mutationFn: () =>
      request('PUT', `/workspace/consents/${encodeURIComponent(client)}`, {
        scopes,
      }),
    onSuccess: () => void queries.invalidateQueries({ queryKey: ['workspace-consents'] }),
  });
  return (
    <button
      type="button"
      className={pill}
      disabled={allow.isPending || allow.isSuccess}
      title={allow.error ? errorText(t, allow.error) : undefined}
      onClick={() => window.confirm(t('apps.everybodyConfirm', { scopes: scopes.join(', ') })) && allow.mutate()}
    >
      {allow.isSuccess ? t('apps.everybodyDone') : t('apps.everybody')}
    </button>
  );
}

/** Everybody lists what the team's administrator let in for every member. */
function Everybody() {
  return <Revocable id="everybody" query="workspace-consents" path="/workspace/consents" field="consents" />;
}

/** Grants are the applications the person let in here, each one theirs to take back. */
export function Grants() {
  return <Revocable id="grants" query="grants" path="/oauth2/grants" field="grants" />;
}

const texts = {
  everybody: { title: 'apps.everybodyTitle', hint: 'apps.everybodyHint', empty: 'apps.everybodyEmpty' },
  grants: { title: 'apps.grants', hint: 'apps.grantsHint', empty: 'apps.grantsEmpty' },
} as const;

/** Revocable is a list of applications let in, each with a way to take it back. */
function Revocable({ id, query, path, field }: { id: keyof typeof texts; query: string; path: string; field: 'consents' | 'grants' }) {
  const t = useT();
  const lang = useAtomValue(langAtom);
  const list = useQuery({ queryKey: [query], queryFn: () => request<Record<string, Grant[]>>('GET', path) });
  const act = useAct([query]);
  const items = list.data?.[field] ?? [];
  const text = texts[id];
  return (
    <section className="rounded-card border border-line bg-card p-5" aria-labelledby={`apps-${id}`}>
      <h2 id={`apps-${id}`} className="text-lg font-extrabold tracking-tight">
        {t(text.title)}
      </h2>
      <p className="text-sm text-ink-muted">{t(text.hint)}</p>
      <Failure error={list.error ?? act.error} />
      {list.isSuccess && items.length === 0 && <p className="py-3 text-sm text-ink-subtle">{t(text.empty)}</p>}
      {items.map((g) => (
        <div key={g.client_id} className={row}>
          <div className="min-w-0 flex-1">
            <p className="truncate font-medium">{g.name}</p>
            <p className="text-sm text-ink-muted">{g.scopes.map((s) => scopeTitle(s, lang)).join(' · ')}</p>
          </div>
          <button
            type="button"
            className={risky}
            disabled={act.isPending}
            onClick={() =>
              window.confirm(t('apps.withdrawConfirm', { name: g.name })) &&
              act.mutate({ method: 'DELETE', path: `${path}/${encodeURIComponent(g.client_id)}` })
            }
          >
            {t('apps.withdraw')}
          </button>
        </div>
      ))}
    </section>
  );
}
