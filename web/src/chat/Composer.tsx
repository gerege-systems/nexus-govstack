import { useRef, useState } from 'react';
import type { Prompt } from '../prompts/prompts';
import type { Upload } from './attach';
import { errorText, useT } from '../lib/i18n';
import { matching } from '../prompts/prompts';
import { Icon } from '../shell/icons';
import { canRecord, useDictation } from './speech';
import { ACCEPT, MAX_FILES, check, read } from './attach';

/** Composer is where a question is written: Enter sends, Shift+Enter breaks the line. */
export function Composer(props: {
  initial?: string;
  label: string;
  busy?: boolean;
  onSend: (text: string, files: Upload[]) => void;
  onStop?: () => void;
  onCancel?: () => void;
  /** attach lets the question carry pictures and documents. */
  attach?: boolean;
  /** prompts are offered by typing "/" and a name; choosing one writes it in. */
  prompts?: Prompt[];
}) {
  const t = useT();
  const [text, setText] = useState(props.initial ?? '');
  const [files, setFiles] = useState<Upload[]>([]);
  const [refusal, setRefusal] = useState<string | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const [active, setActive] = useState(0);
  const [closed, setClosed] = useState(false);
  const offered = closed ? null : matching(text, props.prompts ?? []);
  const choose = (p: Prompt) => {
    setText(p.body);
    setActive(0);
  };
  const dictation = useDictation((heard) => setText((t) => (t ? `${t} ${heard}` : heard)));
  const submit = () => {
    const value = text.trim();
    if ((!value && files.length === 0) || props.busy) return;
    props.onSend(value, files);
    if (!props.initial) {
      setText('');
      setFiles([]);
    }
  };
  const add = async (picked: FileList | null) => {
    setRefusal(null);
    const list = Array.from(picked ?? []);
    if (files.length + list.length > MAX_FILES) {
      setRefusal(t('chat.tooManyFiles', { max: String(MAX_FILES) }));
      return;
    }
    for (const file of list) {
      const why = check(file);
      if (why) {
        setRefusal(t(why === 'tooLarge' ? 'chat.fileTooLarge' : 'chat.fileUnsupported', { name: file.name }));
        return;
      }
    }
    const uploads = await Promise.all(list.map(read));
    setFiles((f) => [...f, ...uploads]);
  };
  return (
    <form
      className="relative flex w-full flex-wrap items-end gap-2 rounded-card border border-line-strong bg-card p-2 pl-3 focus-within:border-link focus-within:ring-1 focus-within:ring-link"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      {(files.length > 0 || refusal) && (
        <ul className="flex w-full flex-wrap gap-2 px-1 pt-1" aria-label={t('chat.attached')}>
          {files.map((f, i) => (
            <li key={`${f.name}-${i}`} className="flex max-w-56 items-center gap-1.5 rounded-full bg-muted py-1 pr-1 pl-3 text-sm">
              <Icon name={f.mime.startsWith('image/') ? 'image' : 'file'} className="size-4 shrink-0 text-ink-muted" />
              <span className="truncate">{f.name}</span>
              <button
                type="button"
                aria-label={t('chat.removeFile', { name: f.name })}
                className="grid size-6 shrink-0 place-items-center rounded-full hover:bg-line"
                onClick={() => setFiles((all) => all.filter((_, j) => j !== i))}
              >
                ×
              </button>
            </li>
          ))}
          {refusal && (
            <li role="alert" className="py-1 text-sm text-danger">
              {refusal}
            </li>
          )}
        </ul>
      )}
      {props.attach && (
        <>
          <input ref={picker} type="file" multiple hidden accept={ACCEPT} onChange={(e) => void add(e.target.files).finally(() => (e.target.value = ''))} />
          <button
            type="button"
            aria-label={t('chat.attach')}
            title={t('chat.attach')}
            disabled={props.busy || files.length >= MAX_FILES}
            className="grid size-10 shrink-0 place-items-center rounded-full text-ink-muted hover:bg-muted disabled:opacity-40"
            onClick={() => picker.current?.click()}
          >
            <Icon name="paperclip" />
          </button>
        </>
      )}
      {offered && offered.length > 0 && (
        <ul
          id="composer-prompts"
          role="listbox"
          aria-label={t('prompts.title')}
          className="absolute right-2 bottom-full left-2 z-10 mb-2 max-h-72 overflow-y-auto rounded-pin border border-line bg-card p-1.5 shadow-xl"
        >
          {offered.map((p, i) => (
            <li
              key={p.id}
              id={`prompt-${p.id}`}
              role="option"
              aria-selected={i === active}
              className={`cursor-pointer rounded-xl px-3 py-2 ${i === active ? 'bg-muted' : 'hover:bg-muted'}`}
              onMouseDown={(e) => {
                e.preventDefault();
                choose(p);
              }}
            >
              <p className="text-sm font-medium">/{p.name}</p>
              <p className="truncate text-xs text-ink-muted">{p.body}</p>
            </li>
          ))}
        </ul>
      )}
      <textarea
        aria-label={t('chat.placeholder')}
        className="max-h-60 min-h-11 flex-1 resize-none bg-transparent px-2 py-2.5 outline-none"
        rows={1}
        placeholder={t('chat.placeholder')}
        value={text}
        autoFocus={!!props.initial}
        onChange={(e) => {
          setText(e.target.value);
          setActive(0);
          setClosed(false);
        }}
        role={offered ? 'combobox' : undefined}
        aria-expanded={offered ? offered.length > 0 : undefined}
        aria-controls={offered ? 'composer-prompts' : undefined}
        aria-activedescendant={offered?.[active] ? `prompt-${offered[active].id}` : undefined}
        onKeyDown={(e) => {
          if (offered && offered.length > 0 && !e.nativeEvent.isComposing) {
            if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
              e.preventDefault();
              setActive((a) => (a + (e.key === 'ArrowDown' ? 1 : offered.length - 1)) % offered.length);
              return;
            }
            if (e.key === 'Enter' || e.key === 'Tab') {
              e.preventDefault();
              choose(offered[active] ?? offered[0]);
              return;
            }
            if (e.key === 'Escape') {
              e.preventDefault();
              setClosed(true);
              return;
            }
          }
          if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
            e.preventDefault();
            submit();
          }
        }}
      />
      {!props.initial && canRecord() && (
        <button
          type="button"
          aria-label={dictation.state === 'recording' ? t('chat.dictateStop') : t('chat.dictate')}
          title={dictation.error ? errorText(t, dictation.error) : dictation.state === 'recording' ? t('chat.dictateStop') : t('chat.dictate')}
          aria-pressed={dictation.state === 'recording'}
          disabled={dictation.state === 'working' || props.busy}
          onClick={() => (dictation.state === 'recording' ? dictation.stop() : void dictation.start())}
          className={`grid size-10 shrink-0 place-items-center rounded-full ${
            dictation.state === 'recording'
              ? 'animate-pulse bg-danger text-card'
              : dictation.error
                ? 'text-danger hover:bg-muted'
                : 'text-ink-muted hover:bg-muted'
          } disabled:opacity-40`}
        >
          <Icon name="mic" />
        </button>
      )}
      {props.onCancel && (
        <button type="button" className="h-10 shrink-0 rounded-full px-4 text-ink-muted hover:bg-muted" onClick={props.onCancel}>
          {t('common.cancel')}
        </button>
      )}
      {props.busy && props.onStop ? (
        <button
          type="button"
          aria-label={t('chat.stop')}
          title={t('chat.stop')}
          className="grid size-10 shrink-0 place-items-center rounded-xl bg-primary text-white hover:bg-primary-strong"
          onClick={props.onStop}
        >
          <Icon name="stop" className="size-4" />
        </button>
      ) : (
        <button
          type="submit"
          aria-label={props.label}
          title={props.label}
          disabled={!text.trim() && files.length === 0}
          className="grid size-10 shrink-0 place-items-center rounded-xl bg-primary text-white hover:bg-primary-strong disabled:bg-muted disabled:text-ink-muted"
        >
          <Icon name="send" />
        </button>
      )}
    </form>
  );
}
