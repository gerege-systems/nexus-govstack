import { useQuery } from '@tanstack/react-query';
import { useAtom } from 'jotai';
import { atomWithStorage } from 'jotai/utils';
import { request } from '../lib/api';
import { useT } from '../lib/i18n';

/** Model is one the deployment offers (GET /ai/models); id is "provider:model". */
export type Model = { id: string; provider: string; name: string; default?: boolean };

const modelsKey = ['ai-models'] as const;

/** modelAtom is the person's pick; '' is the deployment's default. */
const modelAtom = atomWithStorage('nexus.model', '');

/** useModels lists the offered models; none when the list cannot be read, so no picker shows. */
export function useModels(): Model[] {
  const { data } = useQuery({
    queryKey: modelsKey,
    queryFn: () => request<{ models: Model[] }>('GET', '/ai/models'),
    staleTime: 5 * 60_000,
    retry: false,
  });
  return data?.models ?? [];
}

/** usePicked is the pick, falling back to the default when what was kept is no longer offered. */
export function usePicked(models: Model[]): [string, (id: string) => void] {
  const [picked, setPicked] = useAtom(modelAtom);
  const live = models.some((m) => m.id === picked && !m.default) ? picked : '';
  return [live, setPicked];
}

/** label names a model the way the picker does. */
export const label = (models: Model[], id: string) => models.find((m) => m.id === id)?.name ?? id.split(':').pop() ?? id;

/** ModelPicker chooses who answers the next question; hidden when there is only the default. */
export function ModelPicker({ models }: { models: Model[] }) {
  const t = useT();
  const [picked, setPicked] = usePicked(models);
  if (models.length < 2) return null;
  return (
    <select
      aria-label={t('chat.model')}
      className="max-w-48 truncate rounded-full border border-line bg-card px-3 py-1 text-xs text-ink-muted hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-primary"
      value={picked || (models.find((m) => m.default)?.id ?? '')}
      onChange={(e) => setPicked(models.find((m) => m.id === e.target.value)?.default ? '' : e.target.value)}
    >
      {models.map((m) => (
        <option key={m.id} value={m.id}>
          {m.name}
        </option>
      ))}
    </select>
  );
}

/** RetryWith asks a question again of another model. */
export function RetryWith({ models, disabled, onPick }: { models: Model[]; disabled: boolean; onPick: (id: string) => void }) {
  const t = useT();
  if (models.length < 2) return null;
  return (
    <select
      aria-label={t('chat.retryWith')}
      className="rounded bg-transparent px-1 py-0.5 hover:bg-muted hover:text-ink disabled:opacity-40"
      disabled={disabled}
      value=""
      onChange={(e) => e.target.value && onPick(e.target.value)}
    >
      <option value="">{t('chat.retryWith')}</option>
      {models.map((m) => (
        <option key={m.id} value={m.id}>
          {m.name}
        </option>
      ))}
    </select>
  );
}
