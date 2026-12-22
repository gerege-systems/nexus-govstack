import { useEffect, useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router';
import type { Me } from '../lib/types';
import { useT } from '../lib/i18n';
import { useAttention } from '../connectors/Connectors';
import { renews, share, usePlan } from '../settings/plan';
import { settingsPath } from '../settings/path';
import { Icon } from './icons';

/** initials are up to two letters of a name, or of the address when there is none. */
export function initials(me: Pick<Me, 'name' | 'email'>): string {
  const words = (me.name || me.email)
    .trim()
    .split(/[\s@._-]+/)
    .filter(Boolean);
  return words
    .slice(0, 2)
    .map((w) => w[0]!.toUpperCase())
    .join('');
}

/**
 * Account is who is signed in, at the foot of the sidebar: a chip that opens
 * a short menu (the address, this month's use, the settings, signing out) and,
 * beside it, the way to the connectors, marked when one needs attention.
 * ⌘, (Ctrl+, elsewhere) opens the settings from anywhere.
 */
export function Account({ me, onSignOut }: { me: Me; onSignOut: () => void }) {
  const t = useT();
  const navigate = useNavigate();
  const attention = useAttention();
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const chip = useRef<HTMLButtonElement>(null);
  const where = me.workspace_type === 'personal' ? t('shell.personal') : me.workspace_name;

  useEffect(() => {
    const comma = (e: KeyboardEvent) => {
      if (e.key !== ',' || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
      e.preventDefault();
      setOpen(false);
      navigate(settingsPath('general'));
    };
    document.addEventListener('keydown', comma);
    return () => document.removeEventListener('keydown', comma);
  }, [navigate]);

  useEffect(() => {
    if (!open) return;
    box.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus();
    const away = (e: PointerEvent) => !box.current?.contains(e.target as Node) && setOpen(false);
    const key = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      setOpen(false);
      chip.current?.focus();
    };
    document.addEventListener('pointerdown', away);
    document.addEventListener('keydown', key);
    return () => {
      document.removeEventListener('pointerdown', away);
      document.removeEventListener('keydown', key);
    };
  }, [open]);

  const item = 'flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left hover:bg-muted focus:bg-muted focus:outline-none';
  const mac = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);
  return (
    <div ref={box} className="relative flex items-center gap-1">
      {open && (
        <div className="absolute right-0 bottom-full left-0 z-30 mb-2 rounded-2xl border border-line bg-card p-1.5 shadow-xl">
          <p className="truncate px-3 pt-1.5 pb-1 text-sm text-ink-subtle">{me.email}</p>
          <div role="menu" aria-label={t('shell.account')}>
            <Used onOpen={() => setOpen(false)} />
            <div role="group" className="mt-1 border-t border-line pt-1">
              <Link to={settingsPath('general')} role="menuitem" className={item} onClick={() => setOpen(false)}>
                <Icon name="sliders" className="size-[18px] text-ink-muted" />
                <span className="min-w-0 flex-1 truncate">{t('settings.title')}…</span>
                <kbd className="font-sans text-xs text-ink-subtle">{mac ? '⌘,' : 'Ctrl+,'}</kbd>
              </Link>
              {me.administers && (
                <Link to="/admin" role="menuitem" className={item} onClick={() => setOpen(false)}>
                  <Icon name="shield" className="size-[18px] text-ink-muted" />
                  <span className="min-w-0 flex-1 truncate">{t('shell.admin')}</span>
                </Link>
              )}
            </div>
            <div role="group" className="mt-1 border-t border-line pt-1">
              <button type="button" role="menuitem" className={item} onClick={onSignOut}>
                <Icon name="logout" className="size-[18px] text-ink-muted" />
                <span className="min-w-0 flex-1 truncate">{t('shell.signout')}</span>
              </button>
            </div>
          </div>
        </div>
      )}
      <button
        ref={chip}
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className={`flex min-w-0 flex-1 items-center gap-2.5 rounded-xl px-2 py-2 text-left hover:bg-card ${open ? 'bg-card' : ''}`}
      >
        <span aria-hidden className="grid size-8 shrink-0 place-items-center rounded-full bg-primary text-xs font-semibold text-white">
          {initials(me)}
        </span>
        <span className="min-w-0 flex-1 truncate">
          <span className="font-medium">{me.name || me.email}</span>
          <span className="text-ink-subtle"> · {where}</span>
        </span>
      </button>
      <Link
        to={settingsPath('connectors')}
        aria-label={attention > 0 ? `${t('shell.connectors')}: ${t('connectors.needsSignIn')}` : t('shell.connectors')}
        title={t('shell.connectors')}
        className="relative shrink-0 rounded-xl p-2 text-ink-muted hover:bg-card hover:text-ink"
      >
        <Icon name="apps" className="size-5" />
        {attention > 0 && <span aria-hidden className="absolute top-1.5 right-1.5 size-2 rounded-full bg-warn" />}
      </Link>
    </div>
  );
}

/** Used is this month's AI use in the workspace, against its limit when it has one. */
function Used({ onOpen }: { onOpen: () => void }) {
  const t = useT();
  const plan = usePlan();
  const ai = plan.data?.limits.find((l) => l.metric === 'ai_calls');
  if (!ai) return null;
  const part = share(ai);
  return (
    <Link
      to={settingsPath('usage')}
      role="menuitem"
      onClick={onOpen}
      className="flex items-start gap-3 rounded-lg px-3 py-2 hover:bg-muted focus:bg-muted focus:outline-none"
    >
      <Icon name="gauge" className="mt-0.5 size-[18px] text-ink-muted" />
      <span className="min-w-0 flex-1">
        <span className="block">{part === null ? t('usage.aiCount', { n: String(ai.used) }) : t('usage.aiShare', { n: String(part) })}</span>
        <span className="block text-sm text-ink-subtle">{t('usage.renews', { date: renews() })}</span>
      </span>
    </Link>
  );
}
