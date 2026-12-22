import { useQuery } from '@tanstack/react-query';
import { useAtomValue } from 'jotai';
import { useState } from 'react';
import type { Scope } from '../lib/types';
import { langAtom, scopeTitle, useT } from '../lib/i18n';
import { request } from '../lib/api';

type Prompt = {
  client_id: string;
  client_name: string;
  client_uri?: string;
  redirect_uri: string;
  scopes: Scope[];
  user_name?: string;
  user_email?: string;
  already_granted: string[];
  dynamically_registered: boolean;
};

/**
 * Consent is where /oauth2/auth sends a person whose say-so an application
 * needs: who asks, for what, in whose name, and where the browser goes next.
 * The server re-validates the request both when it is described and when it
 * is answered; this screen only shows it and passes the answer on.
 */
export function Consent() {
  const t = useT();
  const lang = useAtomValue(langAtom);
  const query = window.location.search;
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const prompt = useQuery({ queryKey: ['consent', query], queryFn: () => request<Prompt>('GET', `/oauth2/consent${query}`), retry: false });

  const answer = async (approved: boolean) => {
    setBusy(true);
    setFailed(false);
    const form = new URLSearchParams(query);
    form.set('approved', String(approved));
    try {
      const res = await fetch('/api/v1/oauth2/consent', { method: 'POST', credentials: 'same-origin', body: form });
      const body = (await res.json()) as { redirect_to?: string };
      if (!res.ok || !body.redirect_to) throw new Error('refused');
      window.location.assign(body.redirect_to);
    } catch {
      setFailed(true);
      setBusy(false);
    }
  };

  const p = prompt.data;
  const host = p ? hostOf(p.redirect_uri) : '';
  return (
    <main className="grid min-h-full place-items-center p-4">
      <div className="w-full max-w-md rounded-2xl border border-line bg-card p-6 shadow-sm">
        {prompt.isLoading && (
          <p role="status" className="text-ink-muted">
            {t('common.loading')}
          </p>
        )}
        {prompt.isError && (
          <p role="alert" className="text-danger">
            {(prompt.error as { status?: number }).status === 403 ? t('consent.notInstalled') : t('consent.invalid')}
          </p>
        )}
        {p && (
          <>
            <h1 className="text-xl font-bold">{t('consent.ask', { name: p.client_name })}</h1>
            {p.dynamically_registered && <p className="mt-2 rounded-lg bg-muted px-3 py-2 text-sm text-danger">{t('consent.unverified')}</p>}
            <p className="mt-2 text-sm text-ink-muted">
              {t('consent.as', { who: p.user_email ? `${p.user_name || p.user_email} (${p.user_email})` : (p.user_name ?? '') })}
            </p>
            <ul className="mt-4 space-y-3">
              {p.scopes.map((s) => (
                <li key={s.name} className="text-sm">
                  <p className="font-medium">
                    {scopeTitle(s, lang)}
                    {s.sensitive && <span className="ml-2 text-danger">· {t('consent.sensitive')}</span>}
                    {p.already_granted.includes(s.name) && <span className="ml-2 text-ink-subtle">· {t('consent.granted')}</span>}
                  </p>
                  <p className="text-ink-muted">{lang === 'mn' ? s.description_mn || s.description : s.description}</p>
                </li>
              ))}
            </ul>
            <p className="mt-4 text-sm text-ink-subtle">{t('consent.then', { host })}</p>
            {failed && (
              <p role="alert" className="mt-3 text-sm text-danger">
                {t('common.error')}
              </p>
            )}
            <div className="mt-5 flex gap-2">
              <button
                type="button"
                disabled={busy}
                onClick={() => void answer(false)}
                className="flex-1 rounded-xl border border-line-strong px-3 py-2.5 font-semibold hover:bg-muted disabled:opacity-50"
              >
                {t('consent.deny')}
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void answer(true)}
                className="flex-1 rounded-xl bg-primary px-3 py-2.5 font-semibold text-white hover:bg-primary-strong disabled:opacity-50"
              >
                {t('consent.allow')}
              </button>
            </div>
            <p className="mt-4 text-xs text-ink-subtle">{t('consent.revoke')}</p>
          </>
        )}
      </div>
    </main>
  );
}

function hostOf(uri: string): string {
  try {
    return new URL(uri).host;
  } catch {
    return uri;
  }
}
