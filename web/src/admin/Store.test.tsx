import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Store } from './Store';
import { json, renderWith } from '../test/render';

const apps = [
  { id: 'mn.notes', slug: 'notes', name: 'Notes', description: '', type: 'external', surfaces: ['user'], tools: true, offered: false, shipped: false },
  { id: 'mn.core', slug: 'core', name: 'Core', description: '', type: 'module', surfaces: [], tools: false, offered: true, shipped: true },
];

afterEach(() => vi.restoreAllMocks());

describe('Store', () => {
  it('offers a catalogue app and leaves a shipped one alone', async () => {
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation(async (input, init) =>
        (init?.method ?? 'GET') === 'GET' && String(input) === '/api/v1/admin/apps' ? json({ apps }) : new Response(null, { status: 204 }),
      );
    renderWith(<Store />);
    expect(await screen.findByText('Санал болгоогүй · Туслахад tool өгнө')).toBeInTheDocument();
    expect(screen.getByText('Үргэлж бий')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Core/ })).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Санал болгох: Notes' }));
    expect(fetch.mock.calls.some(([u, i]) => u === '/api/v1/admin/apps/mn.notes' && i?.method === 'PUT')).toBe(true);
  });

  it('says when the catalogue could not be read', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ error: 'x' }, 500));
    renderWith(<Store />);
    expect(await screen.findByRole('alert')).toBeInTheDocument();
  });
});
