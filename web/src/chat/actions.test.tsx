import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { Message } from '../lib/types';
import { Actions, markdown } from './actions';
import { json, renderWith } from '../test/render';

const messages: Message[] = [
  { id: 'q1', parent_id: null, role: 'user', content: 'Сайн уу', tools: [], created_at: '' },
  { id: 'a1', parent_id: 'q1', role: 'assistant', content: 'Сайн **байна**', tools: [], created_at: '' },
];

afterEach(() => vi.restoreAllMocks());

describe('Actions', () => {
  it('makes a read-only link to the branch on screen and revokes it', async () => {
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation(async (_input, init) =>
        init?.method === 'DELETE' ? new Response(null, { status: 204 }) : json({ token: 't'.repeat(43), path: `/s#${'t'.repeat(43)}` }, 201),
      );
    renderWith(<Actions conversation="c1" title="Төлөвлөгөө" messages={messages} />);
    await userEvent.click(screen.getByRole('button', { name: 'Хуваалцах' }));
    await userEvent.click(screen.getByRole('button', { name: 'Линк үүсгэх' }));
    expect(await screen.findByRole('textbox', { name: 'Хуваалцах линк' })).toHaveValue(`${window.location.origin}/s#${'t'.repeat(43)}`);
    const [url, init] = fetch.mock.calls[0];
    expect(String(url)).toBe('/api/v1/conversations/c1/share');
    expect(JSON.parse(String(init?.body))).toEqual({ message_id: 'a1' });
    await userEvent.click(screen.getByRole('button', { name: 'Линкийг цуцлах' }));
    expect(fetch.mock.calls.at(-1)?.[1]?.method).toBe('DELETE');
  });

  it('writes the branch as Markdown', () => {
    expect(markdown('Төлөвлөгөө', messages, 'Та', 'Туслах')).toBe('# Төлөвлөгөө\n\n## Та\n\nСайн уу\n\n## Туслах\n\nСайн **байна**\n');
  });
});
