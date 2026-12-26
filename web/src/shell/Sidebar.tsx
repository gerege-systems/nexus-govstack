import { useState } from 'react';
import { NavLink, useLocation } from 'react-router';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import type { Conversation, Me, Workspace } from '../lib/types';
import { errorText, useT } from '../lib/i18n';
import { request } from '../lib/api';
import { conversationKey, conversationsKey } from '../chat/Chat';
import { Invites } from './Invites';
import { Icon } from './icons';
import { Failure, pill, primary } from '../ui';

/** SHOWN is how many recent conversations the sidebar lists before «show all». */
const SHOWN = 8;

const row = 'flex w-full items-center gap-3 rounded-pin px-3 py-2.5 text-left hover:bg-muted';

/**
 * Sidebar is the workspace you are in, the way to another, the places beside
 * chat, and your conversations there: pinned first, then the newest.
 */
export function Sidebar(props: { me: Me; current: string | null; onOpen: (id: string | null) => void }) {
  const t = useT();
  const client = useQueryClient();
  const [q, setQ] = useState('');
  const [all, setAll] = useState(false);
  const { pathname } = useLocation();
  const list = useQuery({
    queryKey: [...conversationsKey, q],
    queryFn: () =>
      q
        ? request<{ conversations: Conversation[] }>('POST', '/conversations/search', { q })
        : request<{ conversations: Conversation[] }>('GET', '/conversations'),
  });
  const conversations = list.data?.conversations ?? [];
  const pinned = conversations.filter((c) => c.pinned);
  const recent = conversations.filter((c) => !c.pinned);
  const place = ({ isActive }: { isActive: boolean }) => `${row} ${isActive ? 'bg-accent font-semibold text-link' : 'text-ink'}`;

  return (
    <nav className="flex h-full flex-col gap-1 p-4" aria-label={t('shell.menu')}>
      <div className="flex items-center gap-2 px-1 pb-2">
        <WorkspaceSwitcher me={props.me} />
      </div>
      <Invites onJoined={(id) => switchTo(id, () => client.clear())} />
      <button
        type="button"
        onClick={() => props.onOpen(null)}
        aria-current={props.current === null && pathname === '/' ? 'page' : undefined}
        className="mb-1 flex min-h-12 w-full items-center justify-center gap-2.5 rounded-xl bg-primary px-4 font-semibold text-white hover:bg-primary-strong"
      >
        <Icon name="plus" className="size-5" />
        {t('shell.new')}
      </button>
      <NavLink to="/blocks" className={(at) => `${place(at)} md:hidden`}>
        <Icon name="blocks" className="size-[18px] text-ink-muted" />
        {t('shell.blocks')}
      </NavLink>
      <NavLink to="/apps" className={(at) => `${place(at)} md:hidden`}>
        <Icon name="apps" className="size-[18px] text-ink-muted" />
        {t('shell.apps')}
      </NavLink>
      <label className="mt-1 flex min-h-11 items-center gap-2 rounded-xl border border-line-strong px-3 text-ink-subtle focus-within:border-link focus-within:text-ink">
        <Icon name="search" className="size-[18px]" />
        <input
          type="search"
          aria-label={t('shell.search')}
          placeholder={t('shell.search')}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          className="min-w-0 flex-1 bg-transparent text-ink outline-none placeholder:text-ink-subtle"
        />
      </label>
      <div className="-mx-1 mt-2 flex-1 overflow-y-auto px-1">
        {list.isError && <p className="px-3 text-sm text-danger">{errorText(t, list.error)}</p>}
        {list.isSuccess && conversations.length === 0 && <p className="px-3 text-sm text-ink-subtle">{t('shell.empty')}</p>}
        {[
          [t('shell.pinned'), pinned, false],
          [t('shell.recent'), recent, true],
        ].map(([title, items, folds]) => {
          const shown = folds && !all ? (items as Conversation[]).slice(0, SHOWN) : (items as Conversation[]);
          return shown.length === 0 ? null : (
            <section key={title as string} className="mb-4">
              <h2 className="px-3 pb-1 font-sans text-sm font-medium text-ink-subtle">{title as string}</h2>
              <ul>
                {shown.map((c) => (
                  <Item
                    key={c.id}
                    conversation={c}
                    active={c.id === props.current}
                    onOpen={() => props.onOpen(c.id)}
                    onChanged={(gone) => {
                      void client.invalidateQueries({
                        queryKey: conversationsKey,
                      });
                      void client.invalidateQueries({
                        queryKey: conversationKey(c.id),
                      });
                      if (gone && c.id === props.current) props.onOpen(null);
                    }}
                  />
                ))}
              </ul>
              {folds && (items as Conversation[]).length > SHOWN && (
                <button type="button" className="px-3 py-1.5 text-sm text-ink-muted hover:text-ink" onClick={() => setAll((a) => !a)}>
                  {all ? t('shell.fewer') : t('shell.all')}
                </button>
              )}
            </section>
          );
        })}
      </div>
    </nav>
  );
}

function Item(props: { conversation: Conversation; active: boolean; onOpen: () => void; onChanged: (gone: boolean) => void }) {
  const t = useT();
  const { conversation: c } = props;
  const [renaming, setRenaming] = useState(false);
  const [title, setTitle] = useState(c.title);
  const [menu, setMenu] = useState(false);
  const patch = async (body: object) => {
    await request('PATCH', `/conversations/${c.id}`, body);
    props.onChanged(false);
  };
  if (renaming) {
    return (
      <li>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            setRenaming(false);
            void patch({ title });
          }}
        >
          <input
            aria-label={t('chat.rename')}
            autoFocus
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            onBlur={() => setRenaming(false)}
            className="w-full rounded-xl border border-primary bg-card px-3 py-2"
          />
        </form>
      </li>
    );
  }
  return (
    <li className="group relative">
      <button
        type="button"
        onClick={props.onOpen}
        aria-current={props.active ? 'page' : undefined}
        className={`flex w-full items-center gap-3 rounded-pin px-3 py-2.5 pr-9 text-left hover:bg-muted ${props.active ? 'bg-accent font-semibold text-link' : ''}`}
      >
        <Icon name={c.pinned ? 'pin' : 'chat'} className="size-[18px] text-ink-subtle" />
        <span className="min-w-0 flex-1 truncate">{c.title || t('shell.new')}</span>
      </button>
      <button
        type="button"
        aria-label={t('shell.menu')}
        aria-expanded={menu}
        onClick={() => setMenu((m) => !m)}
        className="absolute top-2 right-1.5 rounded-lg p-1 text-ink-subtle opacity-100 hover:bg-muted md:opacity-0 md:group-hover:opacity-100 md:focus:opacity-100"
      >
        <Icon name="more" className="size-[18px]" />
      </button>
      {menu && (
        <div role="menu" className="absolute right-0 z-10 mt-1 w-44 rounded-2xl border border-line bg-card p-1.5 shadow-xl">
          {[
            [t('chat.rename'), () => setRenaming(true)],
            [c.pinned ? t('chat.unpin') : t('chat.pin'), () => void patch({ pinned: !c.pinned })],
            [
              t('chat.archive'),
              async () => {
                await request('PATCH', `/conversations/${c.id}`, { archived: true });
                props.onChanged(true);
              },
            ],
            [
              t('chat.delete'),
              async () => {
                if (!window.confirm(t('chat.delete_confirm'))) return;
                await request('DELETE', `/conversations/${c.id}`);
                props.onChanged(true);
              },
            ],
          ].map(([label, act]) => (
            <button
              key={label as string}
              type="button"
              role="menuitem"
              className="block w-full rounded-lg px-3 py-1.5 text-left hover:bg-muted"
              onClick={() => {
                setMenu(false);
                void (act as () => void)();
              }}
            >
              {label as string}
            </button>
          ))}
        </div>
      )}
    </li>
  );
}

/** NEW is the switcher's entry that starts a team. */
const NEW = '__new';

/** switchTo makes another workspace the session's and starts the shell afresh there. */
async function switchTo(id: string, clear: () => void) {
  await request('POST', '/auth/workspace', { workspace_id: id });
  // Everything shown belonged to the other workspace.
  clear();
  window.location.assign('/');
}

function WorkspaceSwitcher({ me }: { me: Me }) {
  const t = useT();
  const client = useQueryClient();
  const [creating, setCreating] = useState(false);
  const { data } = useQuery({
    queryKey: ['workspaces'],
    queryFn: () => request<{ current: string; workspaces: Workspace[] }>('GET', '/me/workspaces'),
  });
  const workspaces = data?.workspaces ?? [];
  const name = (w: Workspace) => (w.type === 'personal' ? t('shell.personal') : w.name);
  if (creating) return <NewTeam onClose={() => setCreating(false)} onCreated={(id) => switchTo(id, () => client.clear())} />;
  return (
    <select
      aria-label={t('shell.workspace')}
      value={me.workspace_id}
      onChange={(e) => (e.target.value === NEW ? setCreating(true) : void switchTo(e.target.value, () => client.clear()))}
      className="min-w-0 flex-1 rounded-xl bg-transparent px-1 py-1.5 font-semibold hover:bg-muted"
    >
      {workspaces.length === 0 && <option value={me.workspace_id}>{me.workspace_type === 'personal' ? t('shell.personal') : me.workspace_name}</option>}
      {workspaces.map((w) => (
        <option key={w.id} value={w.id}>
          {name(w)}
        </option>
      ))}
      <option value={NEW}>+ {t('shell.newTeam')}</option>
    </select>
  );
}

/** NewTeam starts a team: a name, and the person who starts it is its owner. */
function NewTeam({ onClose, onCreated }: { onClose: () => void; onCreated: (id: string) => Promise<void> }) {
  const t = useT();
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  return (
    <form
      className="min-w-0 flex-1 space-y-2"
      onSubmit={async (e) => {
        e.preventDefault();
        setBusy(true);
        setError(null);
        try {
          const made = await request<{ workspace_id: string }>('POST', '/me/workspaces', { name: name.trim() });
          await onCreated(made.workspace_id);
        } catch (err) {
          setError(err);
          setBusy(false);
        }
      }}
    >
      <input
        autoFocus
        aria-label={t('shell.teamName')}
        placeholder={t('shell.teamName')}
        maxLength={100}
        value={name}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => e.key === 'Escape' && onClose()}
        className="w-full rounded-xl border border-line-strong bg-card px-3 py-2 text-sm"
      />
      <div className="flex gap-2">
        <button type="submit" disabled={busy || !name.trim()} className={primary}>
          {t('shell.createTeam')}
        </button>
        <button type="button" onClick={onClose} className={pill}>
          {t('common.cancel')}
        </button>
      </div>
      <Failure error={error} />
    </form>
  );
}
