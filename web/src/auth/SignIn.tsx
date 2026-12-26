import { useState } from 'react';
import { useSetAtom } from 'jotai';
import { startAuthentication } from '@simplewebauthn/browser';
import type { PublicKeyCredentialRequestOptionsJSON } from '@simplewebauthn/browser';
import { errorText, langAtom, useT } from '../lib/i18n';
import { request } from '../lib/api';
import { useMethods, usePlatform } from '../lib/platform';
import { Mark } from '../shell/Mark';
import { EIDButton } from './EIDButton';

const corner = 'look-corner rounded-full px-3.5 py-2 font-medium text-white hover:bg-white/15 lg:text-ink lg:hover:bg-muted';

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
  const methods = useMethods();
  const platform = usePlatform();
  // Until it answers, e-ID alone: the one way in every deployment keeps.
  const provider = methods.data?.enabled ? methods.data.start_url : undefined;
  const local = methods.data?.local_login ?? true;
  const eidOn = local && (methods.data?.eid_login ?? true);
  const passkeyOn = local && !!methods.data?.passkey_login;
  const passwordOn = local && !!methods.data?.username_login;
  const here = new URLSearchParams(window.location.search);
  const refused = here.get('sso_error');
  const startURL = provider && `${provider}?${new URLSearchParams({ next, ...(here.get('again') ? { again: '1' } : {}) })}`;
  // Where people sign in only at the provider, this is the platform's front page: what it is, and one button.
  const front = !!provider && !local;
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

  const field = 'w-full rounded-xl border border-line-strong bg-card px-3.5 py-3 outline-none focus:border-link focus:ring-1 focus:ring-link';

  return (
    <main className="relative flex min-h-full flex-col bg-card lg:grid lg:grid-cols-2">
      {/* On a phone a row of the blue band; on a wide screen the corner over the white half. */}
      <div className="look-band-top flex justify-end gap-1 bg-brand px-3 pt-3 lg:absolute lg:top-8 lg:right-10 lg:bg-transparent lg:p-0">
        {platform.docs && (
          <a href={platform.docs} className={corner}>
            {t('shell.docs')}
          </a>
        )}
        <button type="button" className={corner} onClick={() => setLang((l) => (l === 'mn' ? 'en' : 'mn'))}>
          {t('common.lang')}
        </button>
      </div>
      <div className="look-band bg-brand bg-[url(/rings.svg)] bg-[length:auto_110%] bg-[position:right_-15rem_bottom] bg-no-repeat px-6 pt-3 pb-6 text-white lg:flex lg:flex-col lg:bg-[length:auto_52%] lg:bg-right-bottom lg:px-16 lg:py-14">
        <p className="flex items-center gap-3 font-head text-xl font-extrabold">
          <Mark light className="size-10 text-xl" />
          {platform.name}
        </p>
        <p
          className={`font-head lg:max-w-xl font-extrabold tracking-tight lg:block lg:pt-[14vh] lg:text-5xl/tight ${front ? 'max-w-60 pt-6 text-2xl' : 'hidden'}`}
        >
          {t(platform.has('developer') ? 'signin.aboutDeveloper' : 'signin.about')}
        </p>
      </div>
      <div className="mx-auto w-full max-w-md px-6 py-10 lg:self-center">
        <div className="mb-6 flex items-start justify-between gap-2">
          <div>
            <h1 className="text-4xl font-extrabold tracking-tight">{t(front ? 'signin.front' : 'signin.title')}</h1>
            <p className="mt-1 text-ink-muted">
              {t(!front ? 'signin.lede' : platform.has('developer') ? 'signin.frontDeveloper' : platform.own ? 'signin.frontLede' : 'signin.frontBase')}
            </p>
          </div>
        </div>

        {provider && (
          <>
            <a href={startURL} className="mb-3 block w-full rounded-xl bg-primary px-4 py-3 text-center font-semibold text-white hover:bg-primary-strong">
              {t('signin.provider', { name: methods.data?.provider_name ?? '' })}
            </a>
            {refused && (
              <p role="alert" className="mb-3 text-sm text-danger">
                {t(refused === 'access_denied' ? 'signin.providerDenied' : refused === 'no_account' ? 'signin.providerNoAccount' : 'signin.providerFailed')}
              </p>
            )}
          </>
        )}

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
                className="w-full rounded-xl border-2 border-link px-4 py-3 font-semibold text-link hover:bg-accent disabled:opacity-50"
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
