import { useQuery } from '@tanstack/react-query';
import { useT } from '../lib/i18n';
import { request } from '../lib/api';
import { Failure, Loading, pill, row, useAct } from '../ui';

type StoreApp = {
  id: string;
  slug: string;
  name: string;
  description: string;
  type: string;
  surfaces: string[];
  tools: boolean;
  offered: boolean;
  shipped: boolean;
};

/**
 * Store is what this deployment's App Store offers: people and teams install
 * only from it. An app that ships with the deployment is always there.
 */
export function Store() {
  const t = useT();
  const list = useQuery({ queryKey: ['admin-apps'], queryFn: () => request<{ apps: StoreApp[] }>('GET', '/admin/apps') });
  const act = useAct(['admin-apps', 'apps']);
  const apps = list.data?.apps ?? [];
  return (
    <section className="rounded-card border border-line bg-card p-5" aria-labelledby="admin-store">
      <h2 id="admin-store" className="text-lg font-extrabold tracking-tight">
        {t('admin.store')}
      </h2>
      <p className="text-sm text-ink-muted">{t('admin.storeHint')}</p>
      <Failure error={list.error ?? act.error} />
      {list.isLoading && <Loading className="py-3 text-sm" />}
      {!list.isLoading && apps.length === 0 && <p className="py-3 text-sm text-ink-subtle">{t('admin.storeEmpty')}</p>}
      <div className="mt-2">
        {apps.map((a) => (
          <div key={a.id} className={row}>
            <div className="min-w-0 flex-1 wrap-anywhere">
              <p className="font-medium">{a.name}</p>
              {a.description && <p className="text-sm text-ink-muted">{a.description}</p>}
              <p className="text-xs text-ink-subtle">
                {a.offered ? t('admin.storeOffered') : t('admin.storeNotOffered')}
                {a.tools ? ` · ${t('admin.storeTools')}` : ''}
              </p>
            </div>
            {a.shipped ? (
              <span className="text-xs text-ink-subtle">{t('admin.storeShipped')}</span>
            ) : (
              <button
                type="button"
                className={pill}
                disabled={act.isPending}
                aria-label={`${a.offered ? t('admin.storeWithdraw') : t('admin.storeOffer')}: ${a.name}`}
                onClick={() => act.mutate({ method: a.offered ? 'DELETE' : 'PUT', path: `/admin/apps/${encodeURIComponent(a.id)}` })}
              >
                {a.offered ? t('admin.storeWithdraw') : t('admin.storeOffer')}
              </button>
            )}
          </div>
        ))}
      </div>
    </section>
  );
}
