import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { Offer } from '../lib/types';
import { Failure, pill, primary } from '../ui';
import { roleKey } from '../settings/Members';
import { request } from '../lib/api';
import { useT } from '../lib/i18n';

/**
 * Invites are the teams that invited this person's verified address, each
 * with Join and Decline, at the top of the sidebar until answered. Joining
 * moves the session into the team (onJoined).
 */
export function Invites({ onJoined }: { onJoined: (workspaceID: string) => Promise<void> }) {
  const t = useT();
  const client = useQueryClient();
  const key = ['offers'];
  const list = useQuery({ queryKey: key, queryFn: () => request<{ invitations: Offer[] }>('GET', '/me/invitations') });
  const answer = useMutation({
    mutationFn: ({ offer, accept }: { offer: Offer; accept: boolean }) => request('POST', `/me/invitations/${offer.id}`, { accept }),
    onSuccess: (_, { offer, accept }) => (accept ? onJoined(offer.workspace_id) : client.invalidateQueries({ queryKey: key })),
  });
  const offers = list.data?.invitations ?? [];
  if (offers.length === 0) return null;
  return (
    <section aria-label={t('members.pending')} className="space-y-2 px-1 pb-2">
      {offers.map((offer) => (
        <div key={offer.id} className="space-y-2 rounded-xl border border-line-strong bg-card p-3 text-sm">
          <p>{t('invites.offer', { name: offer.invited_by || '—', team: offer.workspace, role: t(roleKey[offer.role]) })}</p>
          <div className="flex gap-2">
            <button type="button" className={primary} disabled={answer.isPending} onClick={() => answer.mutate({ offer, accept: true })}>
              {t('invites.accept')}
            </button>
            <button type="button" className={pill} disabled={answer.isPending} onClick={() => answer.mutate({ offer, accept: false })}>
              {t('invites.decline')}
            </button>
          </div>
        </div>
      ))}
      <Failure error={answer.error} />
    </section>
  );
}
