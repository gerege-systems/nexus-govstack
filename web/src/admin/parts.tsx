import { useState } from 'react';
import { useT } from '../lib/i18n';
import { pill } from '../ui';

/** Reason asks why before a protective act, and keeps it with the act. */
export function Reason({ label, onSubmit }: { label: string; onSubmit: (reason: string) => void }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState('');
  if (!open) {
    return (
      <button type="button" className={pill} onClick={() => setOpen(true)}>
        {label}
      </button>
    );
  }
  return (
    <form
      className="flex w-full gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        onSubmit(reason.trim());
        setOpen(false);
        setReason('');
      }}
    >
      <input
        autoFocus
        aria-label={t('admin.reason')}
        placeholder={t('admin.reason')}
        value={reason}
        onChange={(e) => setReason(e.target.value)}
        className="min-w-0 flex-1 rounded-xl border border-line-strong bg-card px-2 py-1 text-sm"
      />
      <button type="submit" className={pill} disabled={!reason.trim()}>
        {label}
      </button>
      <button type="button" className={pill} onClick={() => setOpen(false)}>
        {t('common.cancel')}
      </button>
    </form>
  );
}
