import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Archive } from './Archive';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

describe('Archive', () => {
  it('lists archived conversations and brings one back', async () => {
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation(async (_input, init) =>
        init?.method === 'PATCH'
          ? json({})
          : json({ conversations: [{ id: 'c1', title: 'Хуучин', pinned: false, created_at: '', updated_at: '', archived: true }] }),
      );
    renderWith(<Archive />);
    expect(await screen.findByRole('link', { name: 'Хуучин' })).toHaveAttribute('href', '/c/c1');
    expect(String(fetch.mock.calls[0][0])).toBe('/api/v1/conversations?archived=true');
    await userEvent.click(screen.getByRole('button', { name: 'Буцаах' }));
    await waitFor(() => expect(fetch.mock.calls.some(([u, i]) => i?.method === 'PATCH' && String(u) === '/api/v1/conversations/c1')).toBe(true));
    const patch = fetch.mock.calls.find(([, i]) => i?.method === 'PATCH');
    expect(JSON.parse(String(patch?.[1]?.body))).toEqual({ archived: false });
  });
});
