import { useQuery } from '@tanstack/react-query';
import { request } from '../lib/api';

/** Limit is one of the workspace's limits: max null when there is none. */
export type Limit = { metric: string; max: number | null; used: number };
export type Plan = { hard: boolean; limits: Limit[]; actions_this_month: number };

/** usePlan is the workspace's limits and where it stands against them (GET /workspace/plan). */
export const usePlan = () => useQuery({ queryKey: ['plan'], queryFn: () => request<Plan>('GET', '/workspace/plan'), staleTime: 60_000 });

/** share is how much of a limit is used, in whole percent up to 100, or null when there is no limit. */
export const share = (l: Limit): number | null => (l.max === null || l.max <= 0 ? null : Math.min(100, Math.floor((l.used / l.max) * 100)));

/** renews is the first of next month in Ulaanbaatar, when a monthly limit starts again: 2027.01.01. */
export function renews(now = new Date()): string {
  const [y, m] = new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Ulaanbaatar', year: 'numeric', month: '2-digit' }).format(now).split('-').map(Number);
  const year = m === 12 ? y! + 1 : y!;
  const month = m === 12 ? 1 : m! + 1;
  return `${year}.${String(month).padStart(2, '0')}.01`;
}
