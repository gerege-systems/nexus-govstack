import { useMutation, useQueryClient } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { errorText, useT } from './lib/i18n';
import { request } from './lib/api';
import { needsSignIn, signInAgain } from './auth/again';

/** The shared looks: one card, one list row and three buttons for the whole app. */
export const card = 'space-y-3 rounded-card border border-line bg-card p-5 md:p-6';
export const row = 'flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line py-2.5 last:border-0';
export const pill =
  'shrink-0 rounded-xl border border-line-strong bg-card px-3.5 py-1.5 text-sm font-semibold text-link hover:bg-accent disabled:border-line disabled:bg-muted disabled:text-ink-muted';
/** risky is a small button for a deed that takes something away. */
export const risky =
  'shrink-0 rounded-xl border border-line-strong bg-card px-3.5 py-1.5 text-sm font-semibold text-danger hover:bg-danger-soft disabled:border-line disabled:bg-muted disabled:text-ink-muted';
export const primary = 'rounded-xl bg-primary px-4 py-2 text-sm font-semibold text-white hover:bg-primary-strong disabled:bg-muted disabled:text-ink-muted';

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
      <div className="max-w-4xl space-y-6 p-4 md:p-8">
        <header>
          <h1 className="text-3xl font-extrabold tracking-tight">{title}</h1>
          {hint && <p className="mt-1 text-ink-muted">{hint}</p>}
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
