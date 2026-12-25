import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useT } from '../lib/i18n';
import { request } from '../lib/api';
import { Failure, pill, row, useAct } from '../ui';

type Setting = {
  key: string;
  kind: 'bool' | 'int' | 'duration' | 'string' | 'enum';
  default: string;
  options?: string[];
  description: string;
  current: string;
  source: string;
};
type Credential = { name: string; env: string; description: string; source: string; hint?: string };

const field = 'min-w-0 flex-1 rounded-xl border border-line-strong bg-card px-2 py-1 text-sm';

/**
 * Settings are the deployment's switches and values: each with what it does,
 * what it holds now and where that came from. A change is kept with its
 * reason and asks for a recent sign-in.
 */
export function Settings() {
  const t = useT();
  const [q, setQ] = useState('');
  const list = useQuery({ queryKey: ['settings'], queryFn: () => request<{ settings: Setting[] }>('GET', '/admin/settings') });
  const act = useAct(['settings']);
  const needle = q.trim().toLowerCase();
  const shown = (list.data?.settings ?? []).filter((s) => !needle || s.key.includes(needle) || s.description.toLowerCase().includes(needle));
  return (
    <section className="rounded-card border border-line bg-card p-5" aria-labelledby="admin-settings">
      <h2 id="admin-settings" className="text-lg font-extrabold tracking-tight">
        {t('admin.settings')}
      </h2>
      <input
        type="search"
        aria-label={t('admin.settingsSearch')}
        placeholder={t('admin.settingsSearch')}
        value={q}
        onChange={(e) => setQ(e.target.value)}
        className="mt-2 w-full rounded-xl border border-line-strong bg-card px-3 py-2 outline-none focus:border-link"
      />
      <Failure error={list.error ?? act.error} />
      <div className="mt-2">
        {shown.map((s) => (
          <SettingRow
            key={s.key}
            setting={s}
            busy={act.isPending}
            onSave={(value, reason) => act.mutate({ method: 'PUT', path: `/admin/settings/${encodeURIComponent(s.key)}`, body: { value, reason } })}
          />
        ))}
      </div>
    </section>
  );
}

function SettingRow({ setting, busy, onSave }: { setting: Setting; busy: boolean; onSave: (value: string, reason: string) => void }) {
  const t = useT();
  const [value, setValue] = useState(setting.current);
  const [reason, setReason] = useState('');
  const changed = value !== setting.current;
  const choices = setting.kind === 'bool' ? ['true', 'false'] : setting.kind === 'enum' ? (setting.options ?? []) : null;
  const id = `setting-${setting.key}`;
  return (
    <form
      className={`${row} items-start`}
      onSubmit={(e) => {
        e.preventDefault();
        onSave(value, reason.trim());
        setReason('');
      }}
    >
      <div className="w-full min-w-0 wrap-anywhere">
        <label htmlFor={id} className="font-mono text-sm">
          {setting.key}
        </label>
        <span className="ml-2 text-xs text-ink-subtle">{t(`admin.source.${setting.source}` as 'admin.source.default')}</span>
        <p className="text-sm text-ink-muted">{setting.description}</p>
      </div>
      <div className="flex w-full flex-wrap gap-2">
        {choices ? (
          <select id={id} value={value} onChange={(e) => setValue(e.target.value)} className={field}>
            {choices.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
        ) : (
          <input id={id} value={value} onChange={(e) => setValue(e.target.value)} className={field} />
        )}
        {changed && (
          <>
            <input
              aria-label={t('admin.reason')}
              placeholder={t('admin.reason')}
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              className={field}
            />
            <button type="submit" className={pill} disabled={busy || !reason.trim()}>
              {t('admin.save')}
            </button>
          </>
        )}
      </div>
    </form>
  );
}

/**
 * Credentials are the provider keys the platform holds. Their values are never
 * shown back: only where one comes from and its last four characters.
 */
export function Credentials() {
  const t = useT();
  const list = useQuery({ queryKey: ['credentials'], queryFn: () => request<{ credentials: Credential[] }>('GET', '/admin/credentials') });
  const act = useAct(['credentials']);
  return (
    <section className="rounded-card border border-line bg-card p-5" aria-labelledby="admin-credentials">
      <h2 id="admin-credentials" className="text-lg font-extrabold tracking-tight">
        {t('admin.credentials')}
      </h2>
      <p className="text-sm text-ink-muted">{t('admin.credentialsHint')}</p>
      <Failure error={list.error ?? act.error} />
      {list.data?.credentials.map((c) => (
        <CredentialRow
          key={c.name}
          credential={c}
          busy={act.isPending}
          onSet={(value) => act.mutate({ method: 'PUT', path: `/admin/credentials/${encodeURIComponent(c.name)}`, body: { value } })}
          onClear={() =>
            window.confirm(t('admin.clearConfirm', { name: c.name })) &&
            act.mutate({ method: 'DELETE', path: `/admin/credentials/${encodeURIComponent(c.name)}` })
          }
        />
      ))}
    </section>
  );
}

function CredentialRow({ credential, busy, onSet, onClear }: { credential: Credential; busy: boolean; onSet: (value: string) => void; onClear: () => void }) {
  const t = useT();
  const [value, setValue] = useState('');
  const id = `credential-${credential.name}`;
  return (
    <form
      className={`${row} items-start`}
      onSubmit={(e) => {
        e.preventDefault();
        onSet(value);
        setValue('');
      }}
    >
      <div className="w-full min-w-0 wrap-anywhere">
        <label htmlFor={id} className="font-mono text-sm">
          {credential.name}
        </label>
        <span className="ml-2 text-xs text-ink-subtle">
          {credential.source === 'unset'
            ? t('admin.unset')
            : `${t(`admin.source.${credential.source}` as 'admin.source.default')}${credential.hint ? ` · …${credential.hint}` : ''}`}
        </span>
        <p className="text-sm text-ink-muted">{credential.description}</p>
      </div>
      <div className="flex w-full min-w-0 flex-wrap gap-2">
        <input
          id={id}
          type="password"
          autoComplete="off"
          value={value}
          onChange={(e) => setValue(e.target.value)}
          placeholder={t('admin.newValue')}
          className={field}
        />
        <button type="submit" className={pill} disabled={busy || !value.trim()}>
          {t('admin.save')}
        </button>
        {credential.source === 'database' && (
          <button type="button" className={pill} disabled={busy} onClick={onClear}>
            {t('admin.clear')}
          </button>
        )}
      </div>
    </form>
  );
}
