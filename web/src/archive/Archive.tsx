import { Link } from 'react-router';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { Conversation } from '../lib/types';
import { request } from '../lib/api';
import { errorText, useT } from '../lib/i18n';
import { conversationsKey } from '../chat/Chat';
import { Loading, pill } from '../ui';

const archivedKey = ['conversations', 'archived'] as const;

/** Archive lists the conversations put away from the sidebar, to open or bring back. */
export function Archive() {
  const t = useT();
  const client = useQueryClient();
  const { data, isLoading, error } = useQuery({
    queryKey: archivedKey,
    queryFn: () => request<{ conversations: Conversation[] }>('GET', '/conversations?archived=true'),
  });
  const restore = useMutation({
    mutationFn: (id: string) => request('PATCH', `/conversations/${id}`, { archived: false }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: archivedKey });
      void client.invalidateQueries({ queryKey: conversationsKey });
    },
  });
  const list = data?.conversations ?? [];
  return (
    <div className="h-full overflow-y-auto">
      <div className="max-w-4xl space-y-4 p-4 md:p-8">
        <header>
          <h1 className="text-3xl font-extrabold tracking-tight">{t('archive.title')}</h1>
          <p className="text-sm text-ink-muted">{t('archive.hint')}</p>
        </header>
        {isLoading && <Loading className="" />}
        {error && <p className="text-danger">{errorText(t, error)}</p>}
        {data && list.length === 0 && <p className="text-ink-subtle">{t('archive.empty')}</p>}
        {list.length > 0 && (
          <ul className="divide-y divide-line rounded-card border border-line bg-card">
            {list.map((c) => (
              <li key={c.id} className="flex items-center gap-3 px-5 py-3">
                <Link to={`/c/${c.id}`} className="min-w-0 flex-1 truncate hover:underline">
                  {c.title || t('shell.new')}
                </Link>
                <button type="button" className={pill} disabled={restore.isPending} onClick={() => restore.mutate(c.id)}>
                  {t('archive.restore')}
                </button>
              </li>
            ))}
          </ul>
        )}
        {restore.isError && <p className="text-sm text-danger">{errorText(t, restore.error)}</p>}
      </div>
    </div>
  );
}
