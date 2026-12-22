import { screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { Me } from '../lib/types';
import { json, renderWith } from '../test/render';
import { Members } from './Members';

afterEach(() => vi.restoreAllMocks());

const admin: Me = {
  id: 'u2',
  name: 'Admin',
  email: 'admin@example.mn',
  workspace_id: 'w1',
  workspace_name: 'Баг',
  workspace_type: 'team',
  is_admin: true,
  administers: false,
};

const listed = {
  members: [
    { member_id: 'm1', user_id: 'u1', name: 'Owner', email: 'owner@example.mn', role: 'owner', joined_at: '2026-12-01T00:00:00Z' },
    { member_id: 'm2', user_id: 'u2', name: 'Admin', email: 'admin@example.mn', role: 'admin', joined_at: '2026-12-02T00:00:00Z' },
    { member_id: 'm3', user_id: 'u3', name: 'Dorj', email: 'dorj@example.mn', role: 'member', joined_at: '2026-12-03T00:00:00Z' },
  ],
  invitations: [{ id: 'i1', email: 'new@example.mn', role: 'admin', created_at: '2026-12-10T00:00:00Z', expires_at: '2026-12-24T00:00:00Z' }],
};

/** api answers the members list and records every other call. */
function api(answer: (method: string, path: string, body: unknown) => Response = () => json({ status: 'ok' })) {
  const calls: [string, string, unknown][] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const path = String(input).replace('/api/v1', '');
    const method = init?.method ?? 'GET';
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    if (method === 'GET' && path === '/workspace/members') return json(listed);
    calls.push([method, path, body]);
    return answer(method, path, body);
  });
  return calls;
}

describe('Members', () => {
  it('lets an admin change a role, remove a member, invite and revoke; the owner is fixed', async () => {
    const calls = api();
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    renderWith(<Members me={admin} />);

    const dorj = (await screen.findByText('Dorj')).closest('li')!;
    const owner = screen.getByText('Owner').closest('li')!;
    expect(within(owner).getByText('Эзэмшигч')).toBeInTheDocument();
    expect(within(owner).queryByRole('combobox')).toBeNull();
    expect(within(screen.getByText('Admin').closest('li')!).queryByRole('button')).toBeNull();

    await userEvent.selectOptions(within(dorj).getByRole('combobox', { name: 'Dorj-ийн эрх' }), 'admin');
    await userEvent.click(within(dorj).getByRole('button', { name: 'Хасах' }));
    await userEvent.type(screen.getByRole('textbox', { name: 'И-мэйл хаяг' }), 'bold@example.mn');
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Урилгын эрх' }), 'admin');
    await userEvent.click(screen.getByRole('button', { name: 'Урих' }));
    await userEvent.click(within(screen.getByText('new@example.mn').closest('li')!).getByRole('button', { name: 'Цуцлах' }));

    expect(calls).toEqual([
      ['PUT', '/members/m3/role', { role: 'admin' }],
      ['DELETE', '/members/m3', undefined],
      ['POST', '/invitations', { email: 'bold@example.mn', role: 'admin' }],
      ['DELETE', '/invitations/i1', undefined],
    ]);
    expect(await screen.findByText(/Урилга илгээлээ/)).toBeInTheDocument();
  });

  it('lets an admin rename the team, and not to its own name', async () => {
    const calls = api();
    renderWith(<Members me={admin} />);
    const name = await screen.findByRole('textbox', { name: 'Багийн нэр' });
    const save = screen.getByRole('button', { name: 'Хадгалах' });
    expect(save).toBeDisabled();
    await userEvent.clear(name);
    await userEvent.type(name, '  Шинэ баг ');
    await userEvent.click(save);
    expect(calls).toEqual([['PUT', '/workspace', { name: 'Шинэ баг' }]]);
  });

  it('says why an invitation was refused', async () => {
    api(() => json({ error: 'that person is already a member', code: 'already_member' }, 409));
    renderWith(<Members me={admin} />);
    await userEvent.type(await screen.findByRole('textbox', { name: 'И-мэйл хаяг' }), 'dorj@example.mn');
    await userEvent.click(screen.getByRole('button', { name: 'Урих' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('аль хэдийн багийн гишүүн');
  });

  it('is read-only for a member, who may leave', async () => {
    const calls = api((_, path) =>
      path === '/me/workspaces' ? json({ current: 'w1', workspaces: [{ id: 'home', name: '', slug: '', type: 'personal' }] }) : json({}),
    );
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    const assign = vi.fn();
    vi.spyOn(window, 'location', 'get').mockReturnValue({ ...window.location, assign });
    renderWith(<Members me={{ ...admin, id: 'u3', is_admin: false }} />);

    await screen.findByText('Dorj');
    expect(screen.queryByRole('combobox')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Хасах' })).toBeNull();
    expect(screen.queryByRole('textbox', { name: 'И-мэйл хаяг' })).toBeNull();
    expect(screen.queryByRole('textbox', { name: 'Багийн нэр' })).toBeNull();
    expect(screen.queryByText('new@example.mn')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'Багаас гарах' }));
    expect(calls.map(([m, p]) => `${m} ${p}`)).toEqual(['GET /me/workspaces', 'POST /auth/workspace', 'POST /me/workspaces/w1/leave']);
    expect(assign).toHaveBeenCalledWith('/');
  });
});
