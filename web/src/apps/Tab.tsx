import { useCallback, useEffect, useRef, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { useT } from '../lib/i18n';
import { dark, look } from '../lib/theme';
import { event, frameURL, ownSite, parse, reply, safeLink } from './protocol';

type Launch = { app_id: string; name: string; launch_url: string; origin: string; block?: boolean; token?: string; isolation?: 'warn' | 'enforce' };

type State = { kind: 'loading' } | { kind: 'consent'; name: string; scopes: string[] } | { kind: 'open'; launch: Launch } | { kind: 'failed'; status: number };

/**
 * launch asks the server to open an app. A 403 consent_required is an answer
 * with a body to show, not a failure; under enforce a launch URL on this
 * deployment's own site is refused whatever the server said.
 */
async function launch(slug: string, approve: boolean): Promise<State> {
  const res = await fetch(`/api/v1/tabs/${encodeURIComponent(slug)}`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ approve }),
  });
  const body = (await res.json().catch(() => ({}))) as Partial<Launch> & { error?: string; client_name?: string; scopes?: string[] };
  if (res.status === 403 && body.error === 'consent_required') return { kind: 'consent', name: body.client_name ?? '', scopes: body.scopes ?? [] };
  if (!res.ok || !body.launch_url || !body.origin) return { kind: 'failed', status: res.status };
  if (body.isolation !== 'warn' && ownSite(body.launch_url, location.hostname)) return { kind: 'failed', status: 403 };
  return { kind: 'open', launch: body as Launch };
}

const scheme = () => (dark() ? 'dark' : 'light');

/** REFRESH_EVERY is the least time between two launch tokens an app gets. */
const REFRESH_EVERY = 30_000;

/**
 * Tab is an app opened inside the shell: a sandboxed frame on the app's own
 * origin, and the bridge that answers it (protocol.ts). The launch token goes
 * in the fragment, so it reaches the app's script and no server's log.
 */
export function Tab() {
  const t = useT();
  const { slug = '' } = useParams();
  const navigate = useNavigate();
  const frame = useRef<HTMLIFrameElement>(null);
  const [state, setState] = useState<State>({ kind: 'loading' });
  const [title, setTitle] = useState('');
  const [ready, setReady] = useState(false);

  const open = useCallback(
    (approve: boolean) => {
      setState({ kind: 'loading' });
      launch(slug, approve).then(setState, () => setState({ kind: 'failed', status: 0 }));
    },
    [slug],
  );
  useEffect(() => open(false), [open]);

  const current = state.kind === 'open' ? state.launch : null;
  const list = current?.block ? '/blocks' : '/apps';
  useEffect(() => {
    if (!current) return;
    const target = () => frame.current?.contentWindow ?? null;
    const send = (message: unknown) => target()?.postMessage(message, current.origin);
    // A fresh token costs a request against the person's own API budget, so
    // the app gets at most one per REFRESH_EVERY: asked sooner, or while one
    // is on its way, it gets the one it already has.
    let held = { token: current.token, at: Date.now() };
    let pending: Promise<string> | null = null;
    const fresh = (): Promise<string> => {
      if (held.token && Date.now() - held.at < REFRESH_EVERY) return Promise.resolve(held.token);
      if (pending) return pending;
      const next = launch(slug, false)
        .then((again) => {
          const token = again.kind === 'open' ? again.launch.token : undefined;
          if (!token) throw new Error('no launch token');
          held = { token, at: Date.now() };
          return token;
        })
        .finally(() => {
          pending = null;
        });
      pending = next;
      return next;
    };

    async function answer(method: string, params: Record<string, unknown>): Promise<unknown> {
      switch (method) {
        case 'ready':
          setReady(true);
          return null;
        case 'close':
          navigate(list);
          return null;
        case 'setTitle':
          if (typeof params.title !== 'string') throw new Error('title must be a string');
          setTitle(params.title.slice(0, 80));
          return null;
        case 'theme':
          return { scheme: scheme(), look: look() };
        case 'openLink': {
          const url = safeLink(params.url);
          if (!url) throw new Error('only http, https, mailto and tel links open');
          window.open(url, '_blank', 'noopener,noreferrer');
          return null;
        }
        case 'getLaunchToken':
          return { token: await fresh() };
      }
      throw new Error('unsupported method');
    }

    function onMessage(e: MessageEvent) {
      const call = parse(e, target(), current!.origin);
      if (!call) return;
      answer(call.method, call.params).then(
        (value) => send(reply(call.id, true, value)),
        (err: unknown) => send(reply(call.id, false, err instanceof Error ? err.message : String(err))),
      );
    }
    const media = window.matchMedia?.('(prefers-color-scheme: dark)');
    const changed = () => send(event('theme-changed', { scheme: scheme(), look: look() }));
    media?.addEventListener?.('change', changed);
    window.addEventListener('message', onMessage);
    return () => {
      window.removeEventListener('message', onMessage);
      media?.removeEventListener?.('change', changed);
    };
  }, [current, list, navigate, slug]);

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-3 border-b border-line bg-card px-4 py-2.5 md:px-6">
        <Link to={list} className="text-sm text-ink-muted hover:text-ink">
          ← {t(current?.block ? 'blocks.title' : 'apps.title')}
        </Link>
        <span className="truncate font-head text-lg font-extrabold">{title || (current ? current.name : '')}</span>
      </div>
      {state.kind === 'loading' && (
        <p role="status" className="p-6 text-ink-muted">
          {t('common.loading')}
        </p>
      )}
      {state.kind === 'failed' && (
        <p role="alert" className="p-6 text-danger">
          {state.status === 404 ? t('apps.notInstalled') : t('apps.cannotOpen')}
        </p>
      )}
      {state.kind === 'consent' && (
        <div className="mx-auto mt-8 w-full max-w-md rounded-card border border-line bg-card p-5">
          <h2 className="text-xl font-extrabold tracking-tight">{t('consent.ask', { name: state.name })}</h2>
          <ul className="mt-3 list-disc space-y-1 pl-5 text-sm text-ink-muted">
            {state.scopes.map((s) => (
              <li key={s}>{s}</li>
            ))}
          </ul>
          <div className="mt-5 flex gap-2">
            <button
              type="button"
              className="flex-1 rounded-xl bg-primary px-3 py-2.5 font-semibold text-white hover:bg-primary-strong"
              onClick={() => open(true)}
            >
              {t('consent.allow')}
            </button>
            <Link to="/apps" className="flex-1 rounded-xl border border-line-strong px-3 py-2.5 text-center font-semibold hover:bg-muted">
              {t('consent.deny')}
            </Link>
          </div>
        </div>
      )}
      {current && (
        <div className="relative min-h-0 flex-1">
          {!ready && (
            <p role="status" className="absolute inset-x-0 top-0 p-6 text-ink-muted">
              {t('common.loading')}
            </p>
          )}
          <iframe
            ref={frame}
            title={title || current.name}
            src={frameURL(current.launch_url, window.location.origin, current.token, look())}
            className="size-full border-0"
            // Its own origin, scripts and forms; no top navigation, no device
            // permissions. Popups leave the sandbox so a link it opens works.
            sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads"
            allow=""
            referrerPolicy="no-referrer"
          />
        </div>
      )}
    </div>
  );
}
