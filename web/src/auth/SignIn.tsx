import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useSetAtom } from 'jotai';
import { startAuthentication } from '@simplewebauthn/browser';
import type { PublicKeyCredentialRequestOptionsJSON } from '@simplewebauthn/browser';
import { errorText, langAtom, useT } from '../lib/i18n';
import { request } from '../lib/api';
import { EIDButton } from './EIDButton';

/** Which ways in this deployment offers: /auth/sso/config, the switches in /admin. */
type Methods = { eid_login?: boolean; username_login?: boolean; passkey_login?: boolean; dev_login?: boolean };

/**
 * SignIn offers the ways in, strongest first: a passkey (one tap), the national
 * e-ID (e-ID Mongolia's own button: a QR code, or a registration number), and
 * — only where the deployment allows it — a password with its second factor.
 * A passkey and the password are off until an administrator turns them on in
 * /admin; the card shows only what the server would accept.
 */
export function SignIn({ onSignedIn, next = '/' }: { onSignedIn: () => void; next?: string }) {
  const t = useT();
  const setLang = useSetAtom(langAtom);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const methods = useQuery({
    queryKey: ['signin-methods'],
    queryFn: () => request<Methods>('GET', '/auth/sso/config'),
    staleTime: 60_000,
  });
  // Until it answers, e-ID alone: the one way in every deployment keeps.
  const eidOn = methods.data?.eid_login ?? true;
  const passkeyOn = !!methods.data?.passkey_login;
  const passwordOn = !!methods.data?.username_login;
  const [login, setLogin] = useState('');
  const [password, setPassword] = useState('');
  const [challenge, setChallenge] = useState('');
  const [code, setCode] = useState('');

  const run = async (fn: () => Promise<void>) => {
    setError('');
    setBusy(true);
    try {
      await fn();
    } catch (err) {
      if ((err as Error).name !== 'AbortError') setError(errorText(t, err));
    } finally {
      setBusy(false);
    }
  };

  const passkey = () =>
    run(async () => {
      const begun = await request<{ ceremony: string; options: { publicKey: PublicKeyCredentialRequestOptionsJSON } }>('POST', '/auth/passkey/begin');
      const credential = await startAuthentication({ optionsJSON: begun.options.publicKey });
      await request('POST', '/auth/passkey/finish', { ceremony: begun.ceremony, credential });
      onSignedIn();
    });

  const devLogin = () =>
    run(async () => {
      await request('POST', '/auth/dev-login', {});
      onSignedIn();
    });

  const signIn = (e: React.FormEvent) => {
    e.preventDefault();
    void run(async () => {
      if (challenge) {
        await request('POST', '/auth/login/second-factor', { challenge, code: code.trim() });
        onSignedIn();
        return;
      }
      const res = await request<{ second_factor_required?: boolean; challenge?: string }>('POST', '/auth/login', {
        login: login.trim(),
        password,
      });
      if (res.second_factor_required && res.challenge) {
        setChallenge(res.challenge);
        return;
      }
      onSignedIn();
    });
  };

  const field = 'w-full rounded-xl border border-line bg-card px-3 py-2.5 outline-none focus:border-primary';

  return (
    <main className="flex min-h-full items-center justify-center p-4">
      <div className="w-full max-w-sm rounded-2xl border border-line bg-card p-6 shadow-sm">
        <div className="mb-6 flex items-start justify-between gap-2">
          <div>
            <h1 className="text-2xl font-bold">{t('signin.title')}</h1>
            <p className="mt-1 text-ink-muted">{t('signin.lede')}</p>
          </div>
          <button type="button" className="shrink-0 text-sm text-ink-subtle hover:text-ink" onClick={() => setLang((l) => (l === 'mn' ? 'en' : 'mn'))}>
            {t('common.lang')}
          </button>
        </div>

        {passkeyOn && (
          <button
            type="button"
            disabled={busy}
            onClick={passkey}
            className="w-full rounded-xl bg-primary px-4 py-3 font-semibold text-white hover:bg-primary-strong disabled:opacity-60"
          >
            {t('signin.passkey')}
          </button>
        )}

        {eidOn && (
          <div className={passkeyOn ? 'mt-3 mb-2' : 'mb-2'}>
            <EIDButton next={next} onSignedIn={onSignedIn} />
          </div>
        )}

        {passwordOn && (
          <>
            {(eidOn || passkeyOn) && (
              <div className="my-5 flex items-center gap-3 text-sm text-ink-subtle">
                <span className="h-px flex-1 bg-line" />
                {t('signin.or')}
                <span className="h-px flex-1 bg-line" />
              </div>
            )}
            <form onSubmit={signIn} className="space-y-3">
              {challenge ? (
                <input
                  aria-label={t('signin.code')}
                  className={field}
                  placeholder={t('signin.code')}
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  value={code}
                  onChange={(e) => setCode(e.target.value)}
                  autoFocus
                />
              ) : (
                <>
                  <input
                    aria-label={t('signin.email')}
                    className={field}
                    placeholder={t('signin.email')}
                    autoComplete="username"
                    value={login}
                    onChange={(e) => setLogin(e.target.value)}
                  />
                  <input
                    aria-label={t('signin.password')}
                    className={field}
                    type="password"
                    placeholder={t('signin.password')}
                    autoComplete="current-password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                  />
                </>
              )}
              <button
                type="submit"
                disabled={busy}
                className="w-full rounded-xl border border-line-strong px-4 py-2.5 font-semibold hover:bg-muted disabled:opacity-50"
              >
                {t('signin.submit')}
              </button>
            </form>
          </>
        )}

        {methods.data?.dev_login && (
          <button
            type="button"
            disabled={busy}
            onClick={devLogin}
            className="mt-4 w-full rounded-xl border border-dashed border-line-strong px-4 py-2.5 font-semibold hover:bg-muted disabled:opacity-50"
          >
            {t('signin.dev')}
          </button>
        )}

        {error && (
          <p role="alert" className="mt-4 text-sm text-danger">
            {error}
          </p>
        )}
      </div>
    </main>
  );
}
