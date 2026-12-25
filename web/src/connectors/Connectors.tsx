import { useEffect, useRef, useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { request } from '../lib/api';
import { useT } from '../lib/i18n';
import { wide } from '../lib/screen';
import { Icon } from '../shell/icons';
import { Failure, Loading, risky } from '../ui';

export type Connector = {
  id: string;
  kind: 'catalog' | 'mine';
  category?: string;
  auth?: 'oauth' | 'none' | 'desktop' | 'token';
  name: string;
  description: string;
  url?: string;
  installed: boolean;
  connected: boolean;
  enabled: boolean;
};

const key = ['connectors'];
const card = 'rounded-card border border-line bg-card p-5';
const primary = 'shrink-0 rounded-xl bg-primary px-3.5 py-1.5 text-sm font-semibold text-white hover:bg-primary-strong disabled:opacity-40';

/** callback is the page a connector's sign-in returns to; the server accepts only this one. */
const callback = () => `${window.location.origin}/connectors/callback`;

/** NEW is the list entry that adds a server of the person's own. */
const NEW = 'new';

const useList = () => useQuery({ queryKey: key, queryFn: () => request<{ items: Connector[] }>('GET', '/me/connectors') });

/** lapsed is a connector of the person's that has to be signed in to again before it works. */
const lapsed = (c: Connector) => c.installed && c.auth === 'oauth' && !c.connected;

/** useAttention is how many of the person's connectors need them to sign in again. */
export function useAttention(): number {
  const list = useList();
  return (list.data?.items ?? []).filter(lapsed).length;
}

/**
 * Connectors are the services the person lets their assistant use (MCP
 * servers): the platform's catalogue, signed in to with OAuth, and their own.
 * Laid out as a list and the one chosen (?c=): those that need attention
 * first, then theirs, then what can be added. Each is theirs alone, switched
 * on or off, and removed at will.
 */
export function Connectors() {
  const t = useT();
  const client = useQueryClient();
  const [params, setParams] = useSearchParams();
  const list = useList();
  const done = () => void client.invalidateQueries({ queryKey: key });
  const items = (list.data?.items ?? []).filter((c) => c.auth !== 'desktop');
  const attention = items.filter(lapsed);
  const yours = items.filter((c) => c.installed && !lapsed(c));
  const more = items.filter((c) => !c.installed);
  const fallback = list.isSuccess && wide() ? ((attention[0] ?? yours[0] ?? more[0])?.id ?? NEW) : null;
  const chosen = params.get('c') ?? fallback;
  const pick = (id: string | null) => setParams(id ? { c: id } : {}, { replace: true });
  const current = items.find((c) => c.id === chosen);

  const groups: [string, Connector[]][] = [
    [t('connectors.attention'), attention],
    [t('connectors.yours'), yours],
    [t('connectors.more'), more],
  ];
  return (
    <div className="flex h-full flex-col md:flex-row">
      <div className={`min-h-0 shrink-0 overflow-y-auto border-line p-4 md:w-80 md:border-r md:p-5 ${chosen ? 'hidden md:block' : ''}`}>
        <h1 className="px-2 text-3xl font-extrabold tracking-tight">{t('connectors.title')}</h1>
        <p className="px-2 pb-3 text-sm text-ink-muted">{t('connectors.hint')}</p>
        {list.isLoading && <Loading className="px-2 text-sm" />}
        <Failure error={list.error} className="px-2 text-sm" />
        {groups.slice(0, 2).map(([title, group]) =>
          group.length === 0 ? null : (
            <section key={title} className="mb-4">
              <h2 className="px-2 pb-1 text-sm text-ink-subtle">{title}</h2>
              <ul>
                {group.map((c) => (
                  <li key={c.id}>
                    <Row c={c} active={c.id === chosen} onPick={() => pick(c.id)} />
                  </li>
                ))}
              </ul>
            </section>
          ),
        )}
        {list.isSuccess && items.every((c) => !c.installed) && <p className="px-2 pb-3 text-sm text-ink-subtle">{t('connectors.empty')}</p>}
        <button
          type="button"
          aria-current={chosen === NEW ? 'true' : undefined}
          onClick={() => pick(NEW)}
          className={`mb-4 flex w-full items-center gap-3 rounded-xl px-2 py-2 text-left hover:bg-muted ${chosen === NEW ? 'bg-muted font-medium' : ''}`}
        >
          <span className="grid size-9 place-items-center rounded-xl border border-line bg-card">
            <Icon name="plus" className="size-[18px] text-ink-muted" />
          </span>
          {t('connectors.own')}
        </button>
        {groups.slice(2).map(([title, group]) =>
          group.length === 0 ? null : (
            <section key={title} className="mb-4">
              <h2 className="px-2 pb-1 text-sm text-ink-subtle">{title}</h2>
              <ul>
                {group.map((c) => (
                  <li key={c.id}>
                    <Row c={c} active={c.id === chosen} onPick={() => pick(c.id)} />
                  </li>
                ))}
              </ul>
            </section>
          ),
        )}
      </div>
      {chosen && (
        <div className="min-h-0 flex-1 overflow-y-auto p-4 md:p-8">
          <button type="button" className="mb-3 flex items-center gap-2 text-ink-muted md:hidden" onClick={() => pick(null)}>
            <Icon name="back" className="size-[18px]" />
            {t('connectors.title')}
          </button>
          <div className="mx-auto max-w-2xl">
            {current ? (
              <Detail key={current.id} c={current} onChanged={done} onRemoved={() => pick(null)} />
            ) : chosen === NEW ? (
              <Own
                onAdded={() => {
                  done();
                  pick(null);
                }}
              />
            ) : list.isSuccess ? (
              <p className="text-ink-muted">{t('connectors.gone')}</p>
            ) : null}
          </div>
        </div>
      )}
    </div>
  );
}

/** Mark is a connector's tile: the first letter of its name. */
function Mark({ c, big }: { c: Connector; big?: boolean }) {
  return (
    <span aria-hidden className={`grid shrink-0 place-items-center rounded-xl border border-line bg-card font-semibold ${big ? 'size-16 text-2xl' : 'size-9'}`}>
      {c.name.trim().charAt(0).toUpperCase()}
    </span>
  );
}

function Row({ c, active, onPick }: { c: Connector; active: boolean; onPick: () => void }) {
  return (
    <button
      type="button"
      aria-current={active ? 'true' : undefined}
      onClick={onPick}
      className={`flex w-full items-center gap-3 rounded-xl px-2 py-2 text-left hover:bg-muted ${active ? 'bg-muted' : ''}`}
    >
      <Mark c={c} />
      <span className="min-w-0 flex-1">
        <span className="block truncate font-medium">{c.name}</span>
        <Status c={c} />
      </span>
      {lapsed(c) && (
        <span aria-hidden className="grid size-5 place-items-center rounded-full bg-highlight text-xs font-bold text-[#17181c]">
          !
        </span>
      )}
    </button>
  );
}

/** Status is one line on where a connector stands. */
function Status({ c }: { c: Connector }) {
  const t = useT();
  if (lapsed(c)) return <span className="block truncate text-sm text-warn">{t('connectors.needsSignIn')}</span>;
  if (!c.installed) return c.category ? <span className="block truncate text-sm text-ink-subtle">{c.category}</span> : null;
  if (!c.enabled) return <span className="block truncate text-sm text-ink-subtle">{t('connectors.off')}</span>;
  return <span className="block truncate text-sm text-success">{c.auth === 'oauth' ? t('connectors.connected') : t('connectors.on')}</span>;
}

/** Detail is one connector: where it stands and what can be done with it. */
function Detail({ c, onChanged, onRemoved }: { c: Connector; onChanged: () => void; onRemoved: () => void }) {
  const t = useT();
  const [copied, setCopied] = useState(false);
  const connect = useMutation({
    mutationFn: () =>
      request<{ status?: string; authorization_url?: string }>('POST', `/me/connectors/${encodeURIComponent(c.id)}/connect`, { redirect: callback() }),
    onSuccess: (res) => {
      if (res.authorization_url) window.location.assign(res.authorization_url);
      else onChanged();
    },
  });
  const toggle = useMutation({
    mutationFn: () => request('PATCH', `/me/connectors/${encodeURIComponent(c.id)}`, { enabled: !c.enabled }),
    onSuccess: onChanged,
  });
  const remove = useMutation({
    mutationFn: () => request('DELETE', `/me/connectors/${encodeURIComponent(c.id)}`),
    onSuccess: () => {
      onChanged();
      onRemoved();
    },
  });
  const failed = connect.error ?? toggle.error ?? remove.error;
  const busy = connect.isPending || toggle.isPending || remove.isPending;
  return (
    <article className="space-y-5" aria-labelledby="connector-name">
      <div className="overflow-hidden rounded-card border border-line bg-card">
        <div className="flex items-center gap-4 p-5">
          <Mark c={c} big />
          <div className="min-w-0">
            <h2 id="connector-name" className="truncate text-xl font-semibold">
              {c.name}
            </h2>
            <Status c={c} />
            <p className="text-sm text-ink-subtle">{c.kind === 'mine' ? t('connectors.custom') : t('connectors.catalog')}</p>
          </div>
        </div>
        {lapsed(c) && (
          <div role="status" className="flex flex-wrap items-center gap-3 bg-warn-soft px-5 py-4">
            <Icon name="alert" className="size-5 text-warn" />
            <p className="min-w-0 flex-1 text-sm">{t('connectors.lapsed', { name: c.name })}</p>
            <button type="button" className={primary} disabled={busy} onClick={() => connect.mutate()}>
              {t('connectors.reconnect')}
            </button>
          </div>
        )}
      </div>
      <Failure error={failed} />
      {c.description && <p className="text-ink-muted">{c.description}</p>}
      {c.url && (
        <section aria-labelledby="connector-address">
          <h3 id="connector-address" className="pb-2 font-semibold">
            {t('connectors.address')}
          </h3>
          <div className="flex items-center gap-2 rounded-2xl border border-line bg-card px-4 py-3">
            <span className="min-w-0 flex-1 truncate text-ink-muted">{c.url}</span>
            <button
              type="button"
              aria-label={copied ? t('chat.copied') : t('chat.copy')}
              className="rounded-lg p-1 text-ink-muted hover:bg-muted"
              onClick={() => void navigator.clipboard?.writeText(c.url ?? '').then(() => setCopied(true))}
            >
              <Icon name="copy" className="size-[18px]" />
            </button>
          </div>
        </section>
      )}
      {c.installed ? (
        <div className="flex flex-wrap items-center justify-end gap-3">
          {!lapsed(c) && (
            <label className="mr-auto flex items-center gap-2">
              <input type="checkbox" checked={c.enabled} disabled={busy} onChange={() => toggle.mutate()} className="size-4 accent-primary" />
              {t('connectors.on')}
            </label>
          )}
          <button
            type="button"
            className={risky}
            disabled={busy}
            aria-label={`${t('connectors.remove')}: ${c.name}`}
            onClick={() => window.confirm(t('connectors.removeConfirm', { name: c.name })) && remove.mutate()}
          >
            {t('connectors.remove')}…
          </button>
        </div>
      ) : (
        <button type="button" className={primary} disabled={busy} aria-label={`${t('connectors.connect')}: ${c.name}`} onClick={() => connect.mutate()}>
          {t('connectors.connect')}
        </button>
      )}
    </article>
  );
}

/** Own adds a server of the person's own: an https address and, if it needs one, a token. */
function Own({ onAdded }: { onAdded: () => void }) {
  const t = useT();
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [token, setToken] = useState('');
  const add = useMutation({
    mutationFn: () => request('POST', '/me/connectors', { name: name.trim(), url: url.trim(), token: token.trim() }),
    onSuccess: () => {
      setName('');
      setUrl('');
      setToken('');
      onAdded();
    },
  });
  const input = 'min-w-0 rounded-xl border border-line-strong bg-card px-3 py-2';
  return (
    <section className={card} aria-labelledby="connectors-own">
      <h2 id="connectors-own" className="text-lg font-extrabold tracking-tight">
        {t('connectors.own')}
      </h2>
      <p className="text-sm text-ink-muted">{t('connectors.ownHint')}</p>
      <form
        className="mt-3 grid gap-2 sm:grid-cols-2"
        onSubmit={(e) => {
          e.preventDefault();
          add.mutate();
        }}
      >
        <input aria-label={t('connectors.name')} placeholder={t('connectors.name')} value={name} onChange={(e) => setName(e.target.value)} className={input} />
        <input
          type="url"
          aria-label={t('connectors.url')}
          placeholder="https://example.com/mcp"
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          className={input}
        />
        <input
          type="password"
          autoComplete="off"
          aria-label={t('connectors.token')}
          placeholder={t('connectors.token')}
          value={token}
          onChange={(e) => setToken(e.target.value)}
          className={`${input} sm:col-span-2`}
        />
        <div className="sm:col-span-2">
          <button type="submit" className={primary} disabled={!name.trim() || !url.trim().startsWith('https://') || add.isPending}>
            {t('connectors.add')}
          </button>
        </div>
      </form>
      <Failure error={add.error} className="mt-2 text-sm" />
    </section>
  );
}

/** Callback finishes a connector's sign-in with the answer in the address, then goes back to the list. */
export function ConnectorCallback() {
  const navigate = useNavigate();
  const client = useQueryClient();
  const [error, setError] = useState<unknown>(null);
  const sent = useRef(false);
  useEffect(() => {
    if (sent.current) return;
    sent.current = true;
    const q = new URLSearchParams(window.location.search);
    const state = q.get('state') ?? '';
    const code = q.get('code') ?? '';
    request('POST', '/me/connectors/callback', { state, code })
      .then(() => {
        void client.invalidateQueries({ queryKey: key });
        navigate('/settings/connectors', { replace: true });
      })
      .catch(setError);
  }, [client, navigate]);
  return <div className="max-w-4xl p-4 md:p-8">{error ? <Failure error={error} className="" /> : <Loading className="" />}</div>;
}
