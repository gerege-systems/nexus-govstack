import { useSearchParams } from 'react-router';
import { useT } from '../lib/i18n';
import { Failure, pill } from '../ui';

/**
 * LinkError says why linking a way in did not work. A link is a navigation, so
 * the API answers with a redirect to the page it was asked from and the reason
 * in ?link_error= (backend identity/google.go).
 */
export function LinkError() {
  const t = useT();
  const [params, setParams] = useSearchParams();
  const code = params.get('link_error');
  if (!code) return null;
  const close = () =>
    setParams(
      (p) => {
        p.delete('link_error');
        return p;
      },
      { replace: true },
    );
  return (
    <div className="fixed inset-x-4 bottom-4 z-30 mx-auto flex max-w-md flex-wrap items-center gap-3 rounded-card border border-line bg-card p-4 shadow-xl">
      <Failure error={{ code }} />
      <button type="button" className={pill} onClick={close}>
        {t('common.close')}
      </button>
    </div>
  );
}
