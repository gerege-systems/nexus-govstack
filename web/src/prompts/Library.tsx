import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import type { Prompt } from './prompts';
import { request } from '../lib/api';
import { errorText, useT } from '../lib/i18n';
import { promptsKey, usePrompts } from './prompts';
import { Loading, primary } from '../ui';

const field = 'w-full rounded-xl border border-line-strong bg-card p-3 text-sm focus:border-link focus:outline-none';
const quiet = 'rounded-full px-3 py-1.5 text-sm text-ink-muted hover:bg-muted hover:text-ink';

/** Library is the person's saved prompts: add, change, delete. */
export function Library() {
  const t = useT();
  const { data, isLoading, error } = usePrompts();
  const [editing, setEditing] = useState<string | null>(null);
  return (
    <section className="space-y-3 rounded-card border border-line bg-card p-5" aria-labelledby="prompts-title">
      <div>
        <h2 id="prompts-title" className="text-lg font-extrabold tracking-tight">
          {t('prompts.title')}
        </h2>
        <p className="text-sm text-ink-muted">{t('prompts.hint')}</p>
      </div>
      {isLoading && <Loading />}
      {error && <p className="text-sm text-danger">{errorText(t, error)}</p>}
      {data && data.length === 0 && editing !== 'new' && <p className="text-sm text-ink-subtle">{t('prompts.empty')}</p>}
      {data && data.length > 0 && (
        <ul className="divide-y divide-line">
          {data.map((p) =>
            editing === p.id ? (
              <li key={p.id} className="py-3">
                <Form prompt={p} onDone={() => setEditing(null)} />
              </li>
            ) : (
              <Row key={p.id} prompt={p} onEdit={() => setEditing(p.id)} />
            ),
          )}
        </ul>
      )}
      {editing === 'new' ? (
        <Form onDone={() => setEditing(null)} />
      ) : (
        <button type="button" className={primary} onClick={() => setEditing('new')}>
          {t('prompts.add')}
        </button>
      )}
    </section>
  );
}

function Row({ prompt, onEdit }: { prompt: Prompt; onEdit: () => void }) {
  const t = useT();
  const client = useQueryClient();
  const remove = useMutation({
    mutationFn: () => request('DELETE', `/me/prompts/${prompt.id}`),
    onSuccess: () => void client.invalidateQueries({ queryKey: promptsKey }),
  });
  return (
    <li className="flex items-start gap-3 py-3">
      <div className="min-w-0 flex-1">
        <p className="font-medium">/{prompt.name}</p>
        <p className="line-clamp-2 text-sm text-ink-muted">{prompt.body}</p>
        {remove.isError && <p className="text-sm text-danger">{errorText(t, remove.error)}</p>}
      </div>
      <button type="button" className={quiet} onClick={onEdit}>
        {t('prompts.edit')}
      </button>
      <button
        type="button"
        className={quiet}
        disabled={remove.isPending}
        aria-label={t('prompts.delete', { name: prompt.name })}
        onClick={() => remove.mutate()}
      >
        {t('chat.delete')}
      </button>
    </li>
  );
}

function Form({ prompt, onDone }: { prompt?: Prompt; onDone: () => void }) {
  const t = useT();
  const client = useQueryClient();
  const [name, setName] = useState(prompt?.name ?? '');
  const [body, setBody] = useState(prompt?.body ?? '');
  const save = useMutation({
    mutationFn: () => (prompt ? request('PUT', `/me/prompts/${prompt.id}`, { name, body }) : request('POST', '/me/prompts', { name, body })),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: promptsKey });
      onDone();
    },
  });
  return (
    <form
      className="space-y-2"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <input
        aria-label={t('prompts.name')}
        placeholder={t('prompts.name')}
        className={field}
        maxLength={80}
        value={name}
        onChange={(e) => setName(e.target.value)}
      />
      <textarea
        aria-label={t('prompts.body')}
        placeholder={t('prompts.body')}
        className={`${field} min-h-28`}
        maxLength={6000}
        value={body}
        onChange={(e) => setBody(e.target.value)}
      />
      <div className="flex items-center justify-end gap-2">
        {save.isError && <span className="text-sm text-danger">{errorText(t, save.error)}</span>}
        <button type="button" className={quiet} onClick={onDone}>
          {t('common.cancel')}
        </button>
        <button type="submit" className={primary} disabled={!name.trim() || !body.trim() || save.isPending}>
          {t('common.save')}
        </button>
      </div>
    </form>
  );
}
