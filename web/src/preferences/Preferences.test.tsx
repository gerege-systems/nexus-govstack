import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Preferences } from './Preferences';
import { json, renderWith } from '../test/render';
import type { Me } from '../lib/types';

const me: Me = {
  id: 'u1',
  name: 'Бат',
  email: 'bat@example.mn',
  workspace_id: 'w1',
  workspace_name: 'Баг',
  workspace_type: 'team',
  is_admin: false,
  administers: false,
};

afterEach(() => vi.restoreAllMocks());

describe('Preferences', () => {
  it('saves the person’s own instructions and shows the workspace’s read-only to a member', async () => {
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      if (init?.method === 'PUT') return json(JSON.parse(String(init.body)));
      return json({ content: String(input).includes('/workspace/') ? 'Бид трактор зардаг.' : '' });
    });
    renderWith(<Preferences me={me} />);
    expect(await screen.findByText('Бид трактор зардаг.')).toBeInTheDocument();
    const box = await screen.findByRole('textbox', { name: 'Танд зориулсан заавар' });
    expect(screen.getAllByRole('textbox')).toHaveLength(1);
    await userEvent.type(box, 'Би нягтлан бодогч.');
    await userEvent.click(screen.getByRole('button', { name: 'Хадгалах' }));
    expect(await screen.findByText('Хадгаллаа')).toBeInTheDocument();
    const put = fetch.mock.calls.find(([, i]) => i?.method === 'PUT');
    expect(String(put?.[0])).toBe('/api/v1/me/instructions');
    expect(JSON.parse(String(put?.[1]?.body))).toEqual({ content: 'Би нягтлан бодогч.' });
  });

  it('lets a workspace administrator edit the workspace’s instructions', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ content: '' }));
    renderWith(<Preferences me={{ ...me, is_admin: true }} />);
    await waitFor(() => expect(screen.getAllByRole('textbox')).toHaveLength(2));
    expect(screen.getByRole('textbox', { name: 'Workspace-ийн заавар' })).toBeInTheDocument();
  });
});
