import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Route, Routes } from 'react-router';
import type { Me } from '../lib/types';
import { json, renderWith } from '../test/render';
import { Settings } from './Settings';

afterEach(() => vi.restoreAllMocks());

const me: Me = {
  id: 'u1',
  name: 'Бат Болд',
  email: 'bat@example.mn',
  workspace_id: 'w1',
  workspace_name: '',
  workspace_type: 'personal',
  is_admin: true,
  administers: false,
};

const at = (path: string) =>
  renderWith(
    <Routes>
      <Route path="/settings/:part?" element={<Settings me={me} />} />
    </Routes>,
    path,
  );

describe('Settings', () => {
  it('changes the design, and goes back to the platform’s', async () => {
    localStorage.clear();
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ look: 'soft' }));
    at('/settings/general');
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Зөөлөн' })).toBeChecked());
    await userEvent.click(screen.getByRole('radio', { name: 'Тод' }));
    expect(localStorage.getItem('nexus.look')).toBe('"bold"');
    await userEvent.click(screen.getByRole('button', { name: 'Платформын загварыг дагах' }));
    expect(screen.getByRole('radio', { name: 'Зөөлөн' })).toBeChecked();
  });

  it('lists the parts in their groups and shows the one in the address', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () =>
      json({ hard: false, limits: [{ metric: 'ai_calls', max: 200, used: 13 }], actions_this_month: 0 }),
    );
    at('/settings/usage');
    expect(screen.getByRole('heading', { name: 'Туслахын ашиглах зүйлс' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Хамгаалалт' })).toHaveAttribute('href', '/settings/security');
    // Members is a team's part: a personal workspace does not list it.
    expect(screen.queryByRole('link', { name: 'Гишүүд' })).toBeNull();
    expect(await screen.findByRole('progressbar', { name: 'AI хүсэлт энэ сард' })).toHaveAttribute('aria-valuenow', '6');
  });

  it('shows a team its members, with the person’s role beside the team', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ members: [] }));
    renderWith(
      <Routes>
        <Route path="/settings/:part?" element={<Settings me={{ ...me, workspace_type: 'team', workspace_name: 'Баг', is_admin: false }} />} />
      </Routes>,
      '/settings/members',
    );
    expect(screen.getByRole('heading', { name: 'Гишүүд' })).toBeInTheDocument();
    expect(screen.getByText('Баг · Гишүүн')).toBeInTheDocument();
  });

  it('finds a part by name', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ items: [] }));
    at('/settings/general');
    await userEvent.type(screen.getByRole('searchbox'), 'архив');
    expect(screen.getByRole('link', { name: 'Архив' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Хамгаалалт' })).toBeNull();
  });

  it('chooses the theme and the language in General', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ items: [] }));
    at('/settings/general');
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Өнгө' }), 'dark');
    expect(screen.getByRole('combobox', { name: 'Өнгө' })).toHaveValue('dark');
    expect(screen.getByText('bat@example.mn')).toBeInTheDocument();
  });
});
