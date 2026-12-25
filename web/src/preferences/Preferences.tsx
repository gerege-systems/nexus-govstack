import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { Me } from '../lib/types';
import { request } from '../lib/api';
import { errorText, useT } from '../lib/i18n';
import { Library } from '../prompts/Library';
import { Loading, Page, card, primary } from '../ui';

type Instructions = { content: string };

/**
 * Preferences is what the assistant keeps in mind: the person's own
 * instructions in this workspace and, for its administrators, the workspace's.
 */
export function Preferences({ me }: { me: Me }) {
  const t = useT();
  return (
    <Page title={t('preferences.title')} hint={t('preferences.hint', { workspace: me.workspace_name })}>
      <Editor path="/me/instructions" title={t('preferences.mine')} hint={t('preferences.mineHint')} limit={3000} editable />
      {me.workspace_type === 'team' && (
        <Editor
          path="/workspace/instructions"
          title={t('preferences.workspace')}
          hint={me.is_admin ? t('preferences.workspaceHint') : t('preferences.workspaceReadOnly')}
          limit={6000}
          editable={me.is_admin}
        />
      )}
      <Library />
    </Page>
  );
}

function Editor({ path, title, hint, limit, editable }: { path: string; title: string; hint: string; limit: number; editable: boolean }) {
  const t = useT();
  const client = useQueryClient();
  const key = ['instructions', path];
  const { data, isLoading, error } = useQuery({ queryKey: key, queryFn: () => request<Instructions>('GET', path) });
  const [draft, setDraft] = useState<string | null>(null);
  const save = useMutation({
    mutationFn: (content: string) => request<Instructions>('PUT', path, { content }),
    onSuccess: (saved) => {
      client.setQueryData(key, saved);
      setDraft(null);
    },
  });
  const text = draft ?? data?.content ?? '';
  const id = `instructions-${path.replace(/\W/g, '')}`;
  return (
    <section className={card} aria-labelledby={`${id}-title`}>
      <div>
        <h2 id={`${id}-title`} className="text-lg font-extrabold tracking-tight">
          {title}
        </h2>
        <p id={`${id}-hint`} className="text-sm text-ink-muted">
          {hint}
        </p>
      </div>
      {isLoading ? (
        <Loading />
      ) : error ? (
        <p className="text-sm text-danger">{errorText(t, error)}</p>
      ) : editable ? (
        <>
          <textarea
            aria-labelledby={`${id}-title`}
            aria-describedby={`${id}-hint`}
            className="min-h-36 w-full rounded-xl border border-line-strong bg-card p-3 text-sm focus:border-link focus:outline-none"
            maxLength={limit}
            value={text}
            onChange={(e) => setDraft(e.target.value)}
          />
          <div className="flex items-center justify-between gap-3">
            <span className="text-xs text-ink-subtle">
              {text.length}/{limit}
            </span>
            <div className="flex items-center gap-3">
              {save.isError && <span className="text-sm text-danger">{errorText(t, save.error)}</span>}
              {save.isSuccess && draft === null && <span className="text-sm text-ink-muted">{t('preferences.saved')}</span>}
              <button type="button" className={primary} disabled={draft === null || save.isPending} onClick={() => save.mutate(text)}>
                {t('common.save')}
              </button>
            </div>
          </div>
        </>
      ) : (
        <p className="whitespace-pre-wrap text-sm">{data?.content || t('preferences.none')}</p>
      )}
    </section>
  );
}
