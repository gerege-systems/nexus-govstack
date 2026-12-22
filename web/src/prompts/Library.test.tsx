import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Library } from './Library';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

describe('Library', () => {
  it('lists, adds and deletes saved prompts', async () => {
    let prompts = [{ id: 'p1', name: 'Тайлан', body: 'Тайланг товчил', updated_at: '' }];
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const method = init?.method ?? 'GET';
      if (method === 'POST') {
        const body = JSON.parse(String(init?.body));
        prompts = [...prompts, { id: 'p2', ...body, updated_at: '' }];
        return json(prompts[1], 201);
      }
      if (method === 'DELETE') {
        prompts = prompts.filter((p) => !String(input).endsWith(p.id));
        return new Response(null, { status: 204 });
      }
      return json({ prompts });
    });
    renderWith(<Library />);
    expect(await screen.findByText('/Тайлан')).toBeInTheDocument();

    await userEvent.click(screen.getByRole('button', { name: 'Prompt нэмэх' }));
    await userEvent.type(screen.getByRole('textbox', { name: 'Нэр' }), 'Орчуулга');
    await userEvent.type(screen.getByRole('textbox', { name: 'Текст' }), 'Англи руу орчуул');
    await userEvent.click(screen.getByRole('button', { name: 'Хадгалах' }));
    expect(await screen.findByText('/Орчуулга')).toBeInTheDocument();
    const posted = fetch.mock.calls.find(([, i]) => i?.method === 'POST');
    expect(JSON.parse(String(posted?.[1]?.body))).toEqual({ name: 'Орчуулга', body: 'Англи руу орчуул' });

    await userEvent.click(screen.getByRole('button', { name: 'Тайлан-г устгах' }));
    await waitFor(() => expect(screen.queryByText('/Тайлан')).toBeNull());
  });
});
