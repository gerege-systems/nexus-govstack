import { useQuery } from '@tanstack/react-query';
import { useLocation } from 'react-router';
import { request } from '../lib/api';
import { useT } from '../lib/i18n';
import { Markdown } from '../chat/Markdown';
import { stamp } from '../lib/date';
import { Failure, Loading } from '../ui';
import { Mark } from '../shell/Mark';
import { takeShareToken } from './token';

type Shared = { title: string; created_at: string; messages: { role: 'user' | 'assistant'; content: string }[] };

/** Shared is a conversation someone shared: a read-only snapshot of one branch. */
export function Shared() {
  const t = useT();
  // Read again when the address changes: another link opened in this tab.
  useLocation();
  const token = takeShareToken();
  const { data, isLoading, error } = useQuery({
    queryKey: ['share', token],
    queryFn: () => request<Shared>('POST', '/shares/open', { token }),
    retry: false,
  });
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-3xl space-y-6 px-4 py-6">
        {isLoading && <Loading className="" />}
        <Failure error={error} className="" />
        {data && (
          <>
            <header>
              <h1 className="text-3xl font-extrabold tracking-tight">{data.title || t('shell.new')}</h1>
              <p className="text-sm text-ink-muted">{t('share.snapshot', { date: stamp(data.created_at) })}</p>
            </header>
            {data.messages.map((m, i) =>
              m.role === 'user' ? (
                <article key={i} className="flex justify-end">
                  <div className="max-w-[85%] whitespace-pre-wrap rounded-mine bg-accent px-5 py-3">{m.content}</div>
                </article>
              ) : (
                <article key={i} className="flex gap-3">
                  <Mark className="mt-0.5 size-8 text-base" />
                  <div className="min-w-0 flex-1">
                    <Markdown text={m.content} />
                  </div>
                </article>
              ),
            )}
          </>
        )}
      </div>
    </div>
  );
}
