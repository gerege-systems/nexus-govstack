import { useMutation, useQueryClient } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { errorText, useT } from './lib/i18n';
import { request } from './lib/api';
import { needsSignIn, signInAgain } from './auth/again';

/** The shared looks: one card, one list row and two buttons for the whole app. */
export const card = 'space-y-3 rounded-3xl border border-line bg-card p-5';
export const row = 'flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line py-2.5 last:border-0';
export const pill = 'shrink-0 rounded-full bg-muted px-3.5 py-1.5 text-sm font-medium hover:bg-line disabled:opacity-40';
export const primary = 'rounded-full bg-ink px-4 py-2 text-sm font-semibold text-page disabled:opacity-40';

/** useAct sends one request and refreshes the queries it touched. */
export function useAct(keys: string[]) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ method, path, body }: { method: string; path: string; body?: unknown }) => request(method, path, body),
    onSuccess: () => keys.forEach((k) => void client.invalidateQueries({ queryKey: [k] })),
  });
}

/**
 * Failure says what went wrong, in the reader's language; nothing when nothing
 * did. One that a new sign-in answers has the button for it.
 */
export function Failure({ error, className = 'text-sm' }: { error: unknown; className?: string }) {
  const t = useT();
  if (!error) return null;
  return (
    <>
      <p role="alert" className={`${className} text-danger`}>
        {errorText(t, error)}
      </p>
      {needsSignIn((error as { code?: string }).code) && (
        <button type="button" className={pill} onClick={() => void signInAgain()}>
          {t('signin.again')}
        </button>
      )}
    </>
  );
}

/** Page is one settings page: a title, a hint under it, and its cards. */
export function Page({ title, hint, children }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-3xl space-y-6 p-4 md:p-8">
        <header>
          <h1 className="text-2xl font-bold">{title}</h1>
          {hint && <p className="text-sm text-ink-muted">{hint}</p>}
        </header>
        {children}
      </div>
    </div>
  );
}

export function Loading({ className = 'text-sm' }: { className?: string }) {
  const t = useT();
  return <p className={`${className} text-ink-muted`}>{t('common.loading')}</p>;
}
