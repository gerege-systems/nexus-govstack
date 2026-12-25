import { useState } from 'react';
import type { Message } from '../lib/types';
import { useT } from '../lib/i18n';
import { request } from '../lib/api';
import { Icon } from '../shell/icons';
import { Failure } from '../ui';

/** markdown is a branch as a Markdown document. */
export function markdown(title: string, messages: Message[], you: string, assistant: string): string {
  const parts = [`# ${title || '—'}`];
  for (const m of messages) parts.push(`## ${m.role === 'user' ? you : assistant}\n\n${m.content}`);
  return parts.join('\n\n') + '\n';
}

/** download saves text as a file the browser offers to keep. */
function download(name: string, type: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

const fileName = (title: string) => (title.trim() || 'conversation').replace(/[\\/:*?"<>|]+/g, ' ').slice(0, 80);

/** Actions are what can be done with the branch on screen: share it as a read-only link, export it. */
export function Actions({ conversation, title, messages }: { conversation: string; title: string; messages: Message[] }) {
  const t = useT();
  const [open, setOpen] = useState<'share' | 'export' | null>(null);
  const [link, setLink] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [copied, setCopied] = useState(false);
  const last = messages.at(-1);
  const share = async () => {
    setError(null);
    try {
      const made = await request<{ path: string }>('POST', `/conversations/${conversation}/share`, { message_id: last?.id });
      setLink(`${window.location.origin}${made.path}`);
    } catch (err) {
      setError(err);
    }
  };
  const revoke = async () => {
    setError(null);
    try {
      await request('DELETE', `/conversations/${conversation}/share`);
      setLink(null);
      setOpen(null);
    } catch (err) {
      setError(err);
    }
  };
  const pill = 'flex items-center gap-1.5 rounded-full px-3 py-1.5 text-sm text-ink-muted hover:bg-muted hover:text-ink';
  return (
    <div className="relative flex justify-end gap-1">
      <button type="button" className={pill} aria-expanded={open === 'share'} onClick={() => setOpen(open === 'share' ? null : 'share')}>
        <Icon name="share" className="size-4" />
        {t('share.share')}
      </button>
      <button type="button" className={pill} aria-expanded={open === 'export'} onClick={() => setOpen(open === 'export' ? null : 'export')}>
        <Icon name="download" className="size-4" />
        {t('share.export')}
      </button>
      {open === 'share' && (
        <div className="absolute top-full right-0 z-10 mt-1 w-80 max-w-[calc(100vw-2rem)] space-y-3 rounded-2xl border border-line bg-card p-4 shadow-xl">
          <p className="text-sm text-ink-muted">{t('share.hint')}</p>
          {link ? (
            <>
              <input
                aria-label={t('share.link')}
                readOnly
                value={link}
                className="w-full rounded-xl border border-line-strong bg-card px-3 py-2 text-sm"
                onFocus={(e) => e.target.select()}
              />
              <div className="flex justify-between gap-2">
                <button type="button" className="rounded-full px-3 py-1.5 text-sm text-danger hover:bg-muted" onClick={() => void revoke()}>
                  {t('share.revoke')}
                </button>
                <button
                  type="button"
                  className="rounded-xl bg-primary px-4 py-1.5 text-sm font-semibold text-white hover:bg-primary-strong"
                  onClick={() => {
                    void navigator.clipboard?.writeText(link);
                    setCopied(true);
                    setTimeout(() => setCopied(false), 1500);
                  }}
                >
                  {copied ? t('chat.copied') : t('chat.copy')}
                </button>
              </div>
            </>
          ) : (
            <button
              type="button"
              className="w-full rounded-xl bg-primary px-4 py-2 text-sm font-semibold text-white hover:bg-primary-strong"
              disabled={!last}
              onClick={() => void share()}
            >
              {t('share.create')}
            </button>
          )}
          <Failure error={error} />
        </div>
      )}
      {open === 'export' && (
        <div role="menu" className="absolute top-full right-0 z-10 mt-1 w-48 rounded-2xl border border-line bg-card p-1.5 shadow-xl">
          <button
            type="button"
            role="menuitem"
            className="block w-full rounded-lg px-3 py-1.5 text-left hover:bg-muted"
            onClick={() => {
              download(`${fileName(title)}.md`, 'text/markdown', markdown(title, messages, t('share.you'), t('share.assistant')));
              setOpen(null);
            }}
          >
            Markdown (.md)
          </button>
          <button
            type="button"
            role="menuitem"
            className="block w-full rounded-lg px-3 py-1.5 text-left hover:bg-muted"
            onClick={() => {
              const body = {
                title,
                messages: messages.map(({ id, parent_id, role, content, model, created_at }) => ({ id, parent_id, role, content, model, created_at })),
              };
              download(`${fileName(title)}.json`, 'application/json', JSON.stringify(body, null, 2));
              setOpen(null);
            }}
          >
            JSON (.json)
          </button>
        </div>
      )}
    </div>
  );
}
