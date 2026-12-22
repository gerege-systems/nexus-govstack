import { useQuery } from '@tanstack/react-query';
import { request } from '../lib/api';

/** Prompt is a saved prompt, offered in the composer by "/" and its name. */
export type Prompt = { id: string; name: string; body: string; updated_at: string };

export const promptsKey = ['prompts'] as const;

/** usePrompts is the person's own prompts in this workspace, by name. */
export function usePrompts() {
  return useQuery({
    queryKey: promptsKey,
    queryFn: async () => (await request<{ prompts: Prompt[] }>('GET', '/me/prompts')).prompts,
    staleTime: 60_000,
  });
}

/** matching is the prompts a "/word" at the start of the composer names, or null when it names none. */
export function matching(text: string, prompts: Prompt[]): Prompt[] | null {
  const m = /^\/(\S*)$/.exec(text);
  if (!m) return null;
  const q = m[1].toLocaleLowerCase();
  return prompts.filter((p) => p.name.toLocaleLowerCase().includes(q)).slice(0, 8);
}
