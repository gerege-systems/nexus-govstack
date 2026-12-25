import { useEffect, useMemo, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import type { Attachment, Conversation, Message } from '../lib/types';
import type { Model } from './models';
import { ApiError, follow, request, stream } from '../lib/api';
import { errorText, useT } from '../lib/i18n';
import { path } from '../lib/tree';
import { ROOT } from '../lib/types';
import { Markdown, Preview } from './Markdown';
import { Composer } from './Composer';
import { isImage } from './attach';
import { Actions } from './actions';
import { usePrompts } from '../prompts/prompts';
import { stamp } from '../lib/date';
import { ModelPicker, RetryWith, label, useModels, usePicked } from './models';
import { speak } from './speech';
import { Icon } from '../shell/icons';
import { Mark } from '../shell/Mark';
import { Loading } from '../ui';

type Pending = {
  draft: string;
  tools: string[];
  error?: unknown;
  retry?: string;
};
type Confirm = { id: string; tool: string; connector: string };

export const conversationKey = (id: string) => ['conversation', id] as const;
export const conversationsKey = ['conversations'] as const;

/**
 * Chat is one conversation: its branch on screen, the answer as it is written,
 * and the controls LibreChat taught people to expect — edit a question, answer
 * again, move between versions.
 */
export function Chat({ id, onStarted }: { id: string | null; onStarted: (id: string) => void }) {
  const t = useT();
  const client = useQueryClient();
  const [chosen, setChosen] = useState<Record<string, string>>({});
  const [pending, setPending] = useState<Pending | null>(null);
  const [confirm, setConfirm] = useState<Confirm | null>(null);
  const [editing, setEditing] = useState<string | null>(null);
  const [temporary, setTemporary] = useState(false);
  const abort = useRef<AbortController | null>(null);
  const bottom = useRef<HTMLDivElement>(null);
  // The conversation on screen. It runs ahead of `id` once: a conversation
  // started here is shown, its answer streaming, before the address names it.
  const [current, setCurrent] = useState(id);
  const [seen, setSeen] = useState(id);
  if (id !== seen) {
    setSeen(id);
    if (id !== current) {
      setCurrent(id);
      setChosen({});
      setPending(null);
      setConfirm(null);
      setEditing(null);
    }
  }

  const { data, isLoading, error } = useQuery({
    queryKey: conversationKey(current ?? ''),
    queryFn: () => request<Conversation>('GET', `/conversations/${current}`),
    enabled: current !== null,
  });

  const models = useModels();
  const prompts = usePrompts();
  const [model] = usePicked(models);
  const messages = data?.messages ?? [];
  const steps = useMemo(() => path(messages, chosen), [messages, chosen]);

  useEffect(() => {
    bottom.current?.scrollIntoView?.({ block: 'end' });
  }, [steps.length, pending?.draft]);

  // An answer still being written when the conversation is opened (a reload,
  // another device) is picked up where it is, then read back once kept.
  const last = steps.at(-1)?.message;
  const orphan = current !== null && last?.role === 'user' ? last.id : null;
  useEffect(() => {
    if (!orphan || !current || abort.current) return;
    const controller = new AbortController();
    let draft = '';
    let failed = false;
    void follow(
      `/conversations/${current}/live`,
      ({ event, data }) => {
        const value = JSON.parse(data);
        if (event === 'delta') draft += value.text;
        if (event === 'delta' || event === 'tool') {
          setPending((p) => ({ draft, tools: event === 'tool' ? [...(p?.tools ?? []), value.tool] : (p?.tools ?? []) }));
        } else if (event === 'error') {
          failed = true;
          setPending({ draft: '', tools: [], error: new ApiError(502, value.code, value.message), retry: orphan });
        }
      },
      controller.signal,
    )
      .catch(() => undefined)
      .finally(() => {
        if (controller.signal.aborted || failed) return;
        setPending((p) => (p && !p.error ? null : p));
        void client.invalidateQueries({ queryKey: conversationKey(current) });
      });
    return () => controller.abort();
  }, [orphan, current, client]);

  const add = (conversation: string, m: Message) => {
    client.setQueryData<Conversation>(conversationKey(conversation), (c) => (c ? { ...c, messages: [...(c.messages ?? []), m] } : c));
    setChosen((c) => ({ ...c, [m.parent_id ?? '']: m.id }));
  };

  const run = async (conversation: string, url: string, body: unknown, retry?: string) => {
    const controller = new AbortController();
    abort.current = controller;
    setPending({ draft: '', tools: [] });
    setConfirm(null);
    let question = retry;
    try {
      await stream(
        url,
        body,
        ({ event, data }) => {
          const value = JSON.parse(data);
          switch (event) {
            case 'question':
              question = value.question.id;
              add(conversation, value.question);
              break;
            case 'delta':
              setPending((p) => (p ? { ...p, draft: p.draft + value.text } : p));
              break;
            case 'tool':
              setPending((p) => (p ? { ...p, tools: [...p.tools, value.tool] } : p));
              break;
            case 'answer':
              add(conversation, value.answer);
              if (value.confirm) setConfirm(value.confirm);
              setPending(null);
              break;
            case 'error':
              setPending({
                draft: '',
                tools: [],
                error: new ApiError(502, value.code, value.message),
                retry: question,
              });
              break;
          }
        },
        controller.signal,
      );
    } catch (err) {
      if ((err as Error).name === 'AbortError') {
        // The server keeps writing and keeps the answer; read it back shortly.
        setPending(null);
        setTimeout(
          () =>
            void client.invalidateQueries({
              queryKey: conversationKey(conversation),
            }),
          1500,
        );
      } else {
        setPending({ draft: '', tools: [], error: err, retry: question });
      }
    } finally {
      abort.current = null;
      void client.invalidateQueries({ queryKey: conversationsKey });
    }
  };

  const send = async (text: string, parent?: string, extra?: Record<string, unknown>) => {
    let conversation = current;
    if (!conversation) {
      const created = await request<Conversation>('POST', '/conversations', temporary ? { temporary: true } : {});
      setTemporary(false);
      client.setQueryData(conversationKey(created.id), {
        ...created,
        messages: [],
      });
      conversation = created.id;
      setCurrent(created.id);
      onStarted(created.id);
    }
    await run(conversation, `/conversations/${conversation}/messages`, {
      text,
      parent_id: parent,
      ...(model ? { model } : {}),
      ...extra,
    });
  };

  const regenerate = (question: string, other?: string) => {
    const pick = other ?? model;
    const query = pick ? `?model=${encodeURIComponent(pick)}` : '';
    if (current) void run(current, `/conversations/${current}/messages/${question}/answers${query}`, {}, question);
  };

  const busy = pending !== null && !pending.error;

  if (current && isLoading) {
    return <Loading className="p-6" />;
  }
  if (current && error) {
    return (
      <p role="alert" className="p-6 text-danger">
        {errorText(t, error)}
      </p>
    );
  }

  return (
    <div className="flex h-full flex-col">
      <div className="flex-1 overflow-y-auto">
        <div className="mx-auto max-w-3xl space-y-6 px-4 py-6">
          {current && steps.length > 0 && <Actions conversation={current} title={data?.title ?? ''} messages={steps.map((step) => step.message)} />}
          {data?.expires_at && (
            <p className="flex items-center justify-center gap-1.5 text-sm text-ink-muted">
              <Icon name="clock" className="size-4" />
              {t('chat.temporaryUntil', { date: stamp(data.expires_at) })}
            </p>
          )}
          {steps.length === 0 && !pending && (
            <div className="space-y-4 pt-[16vh] text-center">
              <p className="font-head text-4xl font-extrabold tracking-tight">{t('chat.hello')}</p>
              {!current && (
                <div className="space-y-2">
                  <button
                    type="button"
                    aria-pressed={temporary}
                    onClick={() => setTemporary((v) => !v)}
                    className={`inline-flex items-center gap-1.5 rounded-full border px-3.5 py-1.5 text-sm ${
                      temporary ? 'border-primary bg-primary text-white' : 'border-line-strong bg-card hover:bg-muted'
                    }`}
                  >
                    <Icon name="clock" className="size-4" />
                    {t('chat.temporary')}
                  </button>
                  {temporary && <p className="text-sm text-ink-muted">{t('chat.temporaryHint')}</p>}
                </div>
              )}
            </div>
          )}
          {steps.map(({ message, index, count }) => (
            <article key={message.id} className={message.role === 'user' ? 'flex flex-col items-end' : ''}>
              {editing === message.id ? (
                <Composer
                  initial={message.content}
                  label={t('chat.save')}
                  onCancel={() => setEditing(null)}
                  onSend={(text) => {
                    setEditing(null);
                    void send(text, message.parent_id ?? ROOT);
                  }}
                />
              ) : message.role === 'user' ? (
                <>
                  {message.files && current && <Attachments conversation={current} files={message.files} />}
                  {(message.content || !message.files?.length) && (
                    <div className="max-w-[85%] whitespace-pre-wrap rounded-mine bg-accent px-5 py-3">{message.content || '✓'}</div>
                  )}
                </>
              ) : (
                <Answer>
                  {message.tools.length > 0 && <p className="mb-1 text-sm text-ink-subtle">{t('chat.tool', { tool: message.tools.join(', ') })}</p>}
                  <Markdown text={message.content} />
                  {message.widgets?.map((w) => (
                    <figure key={w.uri} className="my-3 overflow-hidden rounded-xl border border-line">
                      <figcaption className="bg-muted px-3 py-1.5 text-sm text-ink-subtle">{t('chat.widget', { connector: w.connector })}</figcaption>
                      <Preview html={w.html} title={t('chat.widget', { connector: w.connector })} />
                    </figure>
                  ))}
                  {message.degraded && <p className="mt-1 text-sm text-ink-subtle">{t('chat.degraded')}</p>}
                </Answer>
              )}
              {editing !== message.id && (
                <Controls
                  conversation={current}
                  message={message}
                  index={index}
                  count={count}
                  busy={busy}
                  onPick={(delta) => {
                    const siblings = messages.filter((m) => (m.parent_id ?? '') === (message.parent_id ?? ''));
                    const next = siblings[index + delta];
                    if (next)
                      setChosen((c) => ({
                        ...c,
                        [message.parent_id ?? '']: next.id,
                      }));
                  }}
                  onEdit={() => setEditing(message.id)}
                  models={models}
                  onRegenerate={(other) => message.parent_id && regenerate(message.parent_id, other)}
                />
              )}
            </article>
          ))}
          {pending && (
            <article aria-live="polite">
              <Answer>
                {pending.tools.length > 0 && <p className="mb-1 text-sm text-ink-subtle">{t('chat.tool', { tool: pending.tools.join(', ') })}</p>}
                {pending.error ? (
                  <div role="alert" className="rounded-xl border border-danger/40 p-3 text-sm text-danger">
                    {errorText(t, pending.error)}
                    {pending.retry && (
                      <button type="button" className="ml-2 underline" onClick={() => regenerate(pending.retry!)}>
                        {t('chat.retry')}
                      </button>
                    )}
                  </div>
                ) : pending.draft ? (
                  <Markdown text={pending.draft} />
                ) : (
                  <p className="animate-pulse text-ink-subtle">{t('chat.writing')}</p>
                )}
              </Answer>
            </article>
          )}
          {confirm && !busy && (
            <div className="rounded-card border border-highlight bg-warn-soft p-5">
              <p>
                {t('chat.confirm', {
                  tool: `${confirm.connector}: ${confirm.tool}`,
                })}
              </p>
              <button
                type="button"
                className="mt-3 rounded-xl bg-primary px-5 py-2 font-semibold text-white hover:bg-primary-strong"
                onClick={() => void send('', last?.id, { confirm })}
              >
                {t('chat.confirm_yes')}
              </button>
            </div>
          )}
          <div ref={bottom} />
        </div>
      </div>
      <div className="px-4 pt-2 pb-2">
        <div className="mx-auto max-w-3xl">
          <Composer
            attach
            prompts={prompts.data}
            label={t('chat.send')}
            busy={busy}
            onStop={() => abort.current?.abort()}
            onSend={(text, files) =>
              void send(text, last?.id, files.length ? { files: files.map(({ name, mime, data }) => ({ name, mime, data })) } : undefined)
            }
          />
          <div className="flex items-center justify-between gap-3 pt-2">
            <ModelPicker models={models} />
            <p className="flex-1 text-center text-sm text-ink-subtle">{t('chat.disclaimer')}</p>
          </div>
        </div>
      </div>
    </div>
  );
}

/** Answer is what the assistant wrote, beside its mark. */
function Answer({ children }: { children: ReactNode }) {
  return (
    <div className="flex gap-3">
      <Mark className="mt-0.5 size-8 text-base" />
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

function Controls(props: {
  conversation: string | null;
  message: Message;
  index: number;
  count: number;
  busy: boolean;
  onPick: (delta: number) => void;
  onEdit: () => void;
  models: Model[];
  onRegenerate: (model?: string) => void;
}) {
  const t = useT();
  const [copied, setCopied] = useState(false);
  const { message, index, count, busy } = props;
  const button = 'rounded px-1.5 py-0.5 hover:bg-muted hover:text-ink disabled:opacity-40';
  return (
    <div className={`mt-1 flex flex-wrap items-center gap-1 text-sm text-ink-subtle ${message.role === 'user' ? '' : 'pl-9'}`}>
      {count > 1 && (
        <>
          <button type="button" className={button} aria-label={t('chat.prev')} disabled={index === 0} onClick={() => props.onPick(-1)}>
            ‹
          </button>
          <span>
            {index + 1}/{count}
          </span>
          <button type="button" className={button} aria-label={t('chat.next')} disabled={index === count - 1} onClick={() => props.onPick(1)}>
            ›
          </button>
        </>
      )}
      <button
        type="button"
        className={button}
        onClick={() => {
          void navigator.clipboard?.writeText(message.content);
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        }}
      >
        {copied ? t('chat.copied') : t('chat.copy')}
      </button>
      {message.role !== 'user' && <ReadAloud text={message.content} className={button} />}
      {message.role !== 'user' && props.conversation && <Rate conversation={props.conversation} message={message} className={button} />}
      {message.role === 'user' ? (
        <button type="button" className={button} disabled={busy} onClick={props.onEdit}>
          {t('chat.edit')}
        </button>
      ) : (
        <>
          <button type="button" className={button} disabled={busy} onClick={() => props.onRegenerate()}>
            {t('chat.regenerate')}
          </button>
          <RetryWith models={props.models} disabled={busy} onPick={(id) => props.onRegenerate(id)} />
          {message.model && props.models.length > 1 && <span className="px-1 text-ink-subtle">{label(props.models, message.model)}</span>}
        </>
      )}
    </div>
  );
}

/** ReadAloud plays an answer as speech; the deployment's provider may not speak, and then it says so. */
function ReadAloud({ text, className }: { text: string; className: string }) {
  const t = useT();
  const [state, setState] = useState<'idle' | 'loading' | 'playing' | 'failed'>('idle');
  return (
    <button
      type="button"
      className={className}
      disabled={state === 'loading'}
      title={state === 'failed' ? t('chat.speakFailed') : undefined}
      onClick={async () => {
        setState('loading');
        try {
          const audio = await speak(text);
          setState('playing');
          audio.onended = () => setState('idle');
          audio.onpause = () => setState('idle');
        } catch {
          setState('failed');
        }
      }}
    >
      {state === 'loading' ? t('common.loading') : state === 'failed' ? t('chat.speakFailed') : t('chat.speak')}
    </button>
  );
}

/** Rate is the person's thumbs on an answer; pressing the chosen one again takes it back. */
function Rate({ conversation, message, className }: { conversation: string; message: Message; className: string }) {
  const t = useT();
  const client = useQueryClient();
  const [failed, setFailed] = useState(false);
  const rate = async (rating: number) => {
    const next = message.rating === rating ? 0 : rating;
    setFailed(false);
    try {
      await request('PUT', `/conversations/${conversation}/messages/${message.id}/feedback`, { rating: next });
      client.setQueryData<Conversation>(conversationKey(conversation), (c) =>
        c ? { ...c, messages: c.messages?.map((m) => (m.id === message.id ? { ...m, rating: next || undefined } : m)) } : c,
      );
    } catch {
      setFailed(true);
    }
  };
  return (
    <>
      <button type="button" className={className} aria-label={t('chat.good')} aria-pressed={message.rating === 1} onClick={() => void rate(1)}>
        <Icon name="thumbUp" className={`size-4 ${message.rating === 1 ? 'text-link' : ''}`} />
      </button>
      <button type="button" className={className} aria-label={t('chat.bad')} aria-pressed={message.rating === -1} onClick={() => void rate(-1)}>
        <Icon name="thumbDown" className={`size-4 ${message.rating === -1 ? 'text-danger' : ''}`} />
      </button>
      {failed && <span className="text-danger">{t('common.error')}</span>}
    </>
  );
}

/** Attachments shows a question's files: pictures as thumbnails, documents as links to download. */
function Attachments({ conversation, files }: { conversation: string; files: Attachment[] }) {
  const t = useT();
  return (
    <ul className="mb-2 flex max-w-[85%] flex-wrap justify-end gap-2" aria-label={t('chat.attached')}>
      {files.map((f) => {
        const href = `/api/v1/conversations/${conversation}/files/${f.id}`;
        return (
          <li key={f.id}>
            {isImage(f.mime) ? (
              <a href={href} target="_blank" rel="noreferrer">
                <img src={href} alt={f.name} loading="lazy" className="max-h-48 max-w-64 rounded-2xl border border-line object-cover" />
              </a>
            ) : (
              <a
                href={href}
                download={f.name}
                className="flex max-w-64 items-center gap-2 rounded-2xl border border-line bg-card px-3 py-2 text-sm hover:bg-muted"
              >
                <Icon name="file" className="size-4 shrink-0 text-ink-muted" />
                <span className="truncate">{f.name}</span>
              </a>
            )}
          </li>
        );
      })}
    </ul>
  );
}
