import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { errorText, useT } from '../lib/i18n';
import { ApiError, request } from '../lib/api';

type Key = { id: string; name: string; expires_at: string; key?: string };
type Block = { id: string; available: boolean; keys: Key[] };
type Sandbox = { url: string; blocks: Block[] };
const names = ['messaging', 'consent', 'registries', 'workflow'] as const;

const field = 'w-full rounded-xl border border-line-strong bg-card px-3 py-2 outline-none focus:border-link';
const small = 'rounded-lg border border-line-strong px-2.5 py-1 text-sm hover:bg-muted disabled:opacity-40';
const day = (iso: string) => iso.slice(0, 10).replaceAll('-', '.');

/** SandboxKeys is where a developer takes a trial key without asking anybody. A deployment without a sandbox shows nothing. */
export function SandboxKeys() {
  const t = useT();
  const client = useQueryClient();
  const sandbox = useQuery({ queryKey: ['sandbox-keys'], queryFn: () => request<Sandbox>('GET', '/sandbox-keys'), retry: false });
  const [block, setBlock] = useState('');
  const [name, setName] = useState('');
  const [made, setMade] = useState<{ block: string; key: string } | null>(null);
  const again = () => client.invalidateQueries({ queryKey: ['sandbox-keys'] });
  const take = useMutation({
    mutationFn: (body: { block: string; name: string }) => request<Key>('POST', '/sandbox-keys', body),
    onSuccess: (key, { block }) => {
      setMade({ block, key: key.key ?? '' });
      setName('');
      void again();
    },
  });
  const revoke = useMutation({
    mutationFn: ({ block, id }: { block: string; id: string }) => request<void>('DELETE', `/sandbox-keys/${block}/${encodeURIComponent(id)}`),
    onSuccess: again,
  });

  const blocks = sandbox.data?.blocks ?? [];
  if (!sandbox.data || blocks.length === 0) return null;
  const label = (id: string) => {
    const known = names.find((n) => n === id);
    return known ? t(`sandbox.${known}`) : id;
  };
  const chosen = block || blocks[0].id;
  const failure = take.error ?? revoke.error;
  return (
    <section className="rounded-card border border-line bg-card p-5" aria-labelledby="sandbox">
      <h2 id="sandbox" className="text-lg font-extrabold tracking-tight">
        {t('sandbox.title')}
      </h2>
      <p className="text-sm text-ink-muted">{t('sandbox.hint')}</p>
      {made && (
        <div role="status" className="mt-3 rounded-2xl border border-primary bg-accent p-4 text-sm">
          <p className="font-semibold">{t('sandbox.once')}</p>
          <p className="mt-2 break-all font-mono">{made.key}</p>
          <p className="mt-1 break-all font-mono text-xs">{`${sandbox.data.url}/${made.block}`}</p>
          <button type="button" className={`${small} mt-2`} onClick={() => setMade(null)}>
            {t('dev.saved')}
          </button>
        </div>
      )}
      {failure && (
        <p role="alert" className="mt-3 text-sm text-danger">
          {failure instanceof ApiError && failure.status === 409 ? t('sandbox.full') : errorText(t, failure)}
        </p>
      )}
      <div className="mt-2">
        {blocks.every((b) => b.available && b.keys.length === 0) && <p className="py-3 text-sm text-ink-subtle">{t('sandbox.none')}</p>}
        {blocks.map((b) => (
          <div key={b.id}>
            {!b.available && <p className="py-2 text-sm text-ink-subtle">{t('sandbox.down', { block: label(b.id) })}</p>}
            {b.keys.map((k) => (
              <div key={k.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line py-3">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-medium">{k.name}</p>
                  <p className="text-xs text-ink-muted">{`${label(b.id)} · ${t('sandbox.until', { date: day(k.expires_at) })}`}</p>
                </div>
                <button
                  type="button"
                  className={small}
                  disabled={revoke.isPending}
                  onClick={() => window.confirm(t('sandbox.revokeConfirm', { name: k.name })) && revoke.mutate({ block: b.id, id: k.id })}
                >
                  {t('sandbox.revoke')}
                </button>
              </div>
            ))}
          </div>
        ))}
      </div>
      <form
        className="mt-4 grid gap-3 sm:grid-cols-[12rem_1fr_auto] sm:items-end"
        onSubmit={(e) => {
          e.preventDefault();
          take.mutate({ block: chosen, name: name.trim() });
        }}
      >
        <label className="text-sm">
          {t('sandbox.block')}
          <select className={field} value={chosen} onChange={(e) => setBlock(e.target.value)}>
            {blocks.map((b) => (
              <option key={b.id} value={b.id}>
                {label(b.id)}
              </option>
            ))}
          </select>
        </label>
        <label className="text-sm">
          {t('sandbox.name')}
          <input className={field} required maxLength={200} value={name} onChange={(e) => setName(e.target.value)} />
        </label>
        <button
          type="submit"
          disabled={take.isPending}
          className="rounded-xl bg-primary px-4 py-2.5 font-semibold text-white hover:bg-primary-strong disabled:opacity-50"
        >
          {t('sandbox.take')}
        </button>
      </form>
    </section>
  );
}

/** TrialKeys is the same as a page of its own, for the platform that is for developers. */
export function TrialKeys() {
  const t = useT();
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-4xl space-y-6 p-4 md:p-8">
        <h1 className="text-3xl font-extrabold tracking-tight">{t('sandbox.page')}</h1>
        <SandboxKeys />
      </div>
    </div>
  );
}
