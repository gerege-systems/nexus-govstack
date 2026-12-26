import type { ReactNode } from 'react';
import { useSetAtom } from 'jotai';
import { langAtom, useT } from '../lib/i18n';
import { usePlatform } from '../lib/platform';
import { Mark } from '../shell/Mark';

/**
 * Frame is a page outside the shell, for one thing: a sign-in that comes back,
 * an application that asks. A blue band has the platform's name, and the card
 * with what is asked lies over its lower edge.
 */
export function Frame({ children, className = 'max-w-md' }: { children: ReactNode; className?: string }) {
  const { name } = usePlatform();
  const t = useT();
  const setLang = useSetAtom(langAtom);
  return (
    <main className="relative min-h-full bg-page">
      <div className="look-band h-60 bg-brand bg-[url(/rings.svg)] bg-[length:auto_100%] bg-right-bottom bg-no-repeat px-4 pt-6 text-white sm:pt-8">
        <p className={`mx-auto flex items-center gap-3 pr-24 font-head text-xl font-extrabold sm:pr-0 ${className}`}>
          <Mark light className="size-10 text-xl" />
          {name}
        </p>
      </div>
      <button
        type="button"
        className="look-corner absolute top-3 right-3 rounded-full px-3.5 py-2 font-medium text-white hover:bg-white/15 lg:top-8 lg:right-10"
        onClick={() => setLang((l) => (l === 'mn' ? 'en' : 'mn'))}
      >
        {t('common.lang')}
      </button>
      <div className={`mx-auto -mt-32 px-4 pb-10 ${className}`}>
        <div className="rounded-card border border-line bg-card p-6 shadow-lg sm:p-8">{children}</div>
      </div>
    </main>
  );
}
