import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { startRegistration } from '@simplewebauthn/browser';
import type { PublicKeyCredentialCreationOptionsJSON } from '@simplewebauthn/browser';
import { ApiError, request } from '../lib/api';
import { useT } from '../lib/i18n';
import { Failure, card, primary, risky } from '../ui';

type Passkey = {
  id: string;
  name: string;
  created_at: string;
  last_used_at: string | null;
};
type TwoFactor = { enabled: boolean; recovery_codes_remaining: number };

/** off is a refusal that means this deployment has the method switched off. */
const off = (err: unknown) => err instanceof ApiError && (err.status === 404 || err.code === 'sign_in_method_disabled');

/**
 * Security is how a person proves more than a password: their passkeys and
 * their authenticator app. The deployment's administration asks for one of
 * them, so an administrator is sent here to add one.
 */
export function Security() {
  const t = useT();
  return (
    <div className="h-full overflow-y-auto">
      <div className="max-w-4xl space-y-6 p-4 md:p-8">
        <header>
          <h1 className="text-3xl font-extrabold tracking-tight">{t('security.title')}</h1>
          <p className="text-sm text-ink-muted">{t('security.hint')}</p>
        </header>
        <Passkeys />
        <Authenticator />
      </div>
    </div>
  );
}

function Passkeys() {
  const t = useT();
  const client = useQueryClient();
  const list = useQuery({
    queryKey: ['passkeys'],
    queryFn: () => request<{ passkeys: Passkey[] }>('GET', '/me/authentication/passkeys'),
  });
  const add = useMutation({
    mutationFn: async () => {
      const begun = await request<{
        ceremony: string;
        options: { publicKey: PublicKeyCredentialCreationOptionsJSON };
      }>('POST', '/me/authentication/passkeys/begin');
      const credential = await startRegistration({
        optionsJSON: begun.options.publicKey,
      });
      await request('POST', '/me/authentication/passkeys', {
        ceremony: begun.ceremony,
        name: navigator.platform || 'Passkey',
        credential,
      });
    },
    onSuccess: () => void client.invalidateQueries({ queryKey: ['passkeys'] }),
  });
  const remove = useMutation({
    mutationFn: (id: string) => request('DELETE', `/me/authentication/passkeys/${encodeURIComponent(id)}`),
    onSuccess: () => void client.invalidateQueries({ queryKey: ['passkeys'] }),
  });
  const passkeys = list.data?.passkeys ?? [];
  const failed = add.error ?? remove.error ?? list.error;
  return (
    <section className={card} aria-labelledby="security-passkeys">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 id="security-passkeys" className="text-lg font-extrabold tracking-tight">
          {t('security.passkeys')}
        </h2>
        {!off(add.error) && (
          <button type="button" className={primary} disabled={add.isPending} onClick={() => add.mutate()}>
            {t('security.passkeyAdd')}
          </button>
        )}
      </div>
      <p className="text-sm text-ink-muted">{t('security.passkeysHint')}</p>
      {off(add.error) ? <p className="text-sm text-ink-subtle">{t('security.off')}</p> : <Failure error={failed} />}
      {list.isSuccess && passkeys.length === 0 && <p className="text-sm text-ink-subtle">{t('security.passkeysEmpty')}</p>}
      <ul>
        {passkeys.map((p) => (
          <li key={p.id} className="flex items-center gap-3 border-b border-line py-2.5 last:border-0">
            <span className="min-w-0 flex-1 truncate">{p.name}</span>
            <button
              type="button"
              className={risky}
              disabled={remove.isPending}
              onClick={() => window.confirm(t('security.passkeyRemoveConfirm', { name: p.name })) && remove.mutate(p.id)}
            >
              {t('security.remove')}
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}

function Authenticator() {
  const t = useT();
  const client = useQueryClient();
  const [code, setCode] = useState('');
  const [codes, setCodes] = useState<string[] | null>(null);
  const status = useQuery({
    queryKey: ['totp'],
    queryFn: () => request<TwoFactor>('GET', '/me/authentication/totp'),
  });
  const setup = useMutation({
    mutationFn: () => request<{ secret: string; otpauth_uri: string }>('POST', '/me/authentication/totp/setup'),
  });
  const done = () => {
    setCode('');
    void client.invalidateQueries({ queryKey: ['totp'] });
  };
  const confirm = useMutation({
    mutationFn: () => request<{ recovery_codes: string[] }>('POST', '/me/authentication/totp/confirm', { code: code.trim() }),
    onSuccess: (res) => {
      setCodes(res.recovery_codes);
      setup.reset();
      done();
    },
  });
  const disable = useMutation({
    mutationFn: () => request('POST', '/me/authentication/totp/disable', { code: code.trim() }),
    onSuccess: done,
  });
  const enabled = status.data?.enabled ?? false;
  const failed = setup.error ?? confirm.error ?? disable.error ?? status.error;
  const input = (
    <input
      inputMode="numeric"
      autoComplete="one-time-code"
      aria-label={t('security.code')}
      placeholder={t('security.code')}
      value={code}
      onChange={(e) => setCode(e.target.value)}
      className="w-40 rounded-xl border border-line-strong bg-card px-3 py-2"
    />
  );
  return (
    <section className={card} aria-labelledby="security-totp">
      <h2 id="security-totp" className="text-lg font-extrabold tracking-tight">
        {t('security.totp')}
      </h2>
      <p className="text-sm text-ink-muted">{t('security.totpHint')}</p>
      {status.isSuccess && (
        <p className={`text-sm ${enabled ? 'text-success' : 'text-ink-subtle'}`}>
          {enabled
            ? t('security.totpOn', {
                count: String(status.data.recovery_codes_remaining),
              })
            : t('security.totpOffState')}
        </p>
      )}
      {off(setup.error) ? <p className="text-sm text-ink-subtle">{t('security.off')}</p> : <Failure error={failed} />}
      {codes && (
        <div className="rounded-2xl border border-highlight bg-warn-soft p-4">
          <p className="text-sm">{t('security.recovery')}</p>
          <ul className="mt-2 grid grid-cols-2 gap-1 font-mono text-sm">
            {codes.map((c) => (
              <li key={c}>{c}</li>
            ))}
          </ul>
        </div>
      )}
      {status.isSuccess && !enabled && !setup.data && !off(setup.error) && (
        <button type="button" className={primary} disabled={setup.isPending} onClick={() => setup.mutate()}>
          {t('security.totpSetup')}
        </button>
      )}
      {setup.data && (
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            confirm.mutate();
          }}
        >
          <p className="text-sm">{t('security.totpScan')}</p>
          <p className="font-mono text-sm break-all select-all rounded-xl bg-muted px-3 py-2">{setup.data.secret}</p>
          <a href={setup.data.otpauth_uri} className="text-sm text-link underline">
            {t('security.totpOpen')}
          </a>
          <div className="flex flex-wrap gap-2">
            {input}
            <button type="submit" className={primary} disabled={code.trim().length < 6 || confirm.isPending}>
              {t('security.confirm')}
            </button>
          </div>
        </form>
      )}
      {enabled && (
        <form
          className="flex flex-wrap gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            disable.mutate();
          }}
        >
          {input}
          <button type="submit" className={risky} disabled={code.trim().length < 6 || disable.isPending}>
            {t('security.totpDisable')}
          </button>
        </form>
      )}
    </section>
  );
}
