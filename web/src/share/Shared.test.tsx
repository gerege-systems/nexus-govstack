import { screen } from '@testing-library/react';
import { Route, Routes } from 'react-router';
import { Shared } from './Shared';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

const at = (token: string) =>
  renderWith(
    <Routes>
      <Route path="/s/:token" element={<Shared />} />
    </Routes>,
    `/s/${token}`,
  );

describe('Shared', () => {
  it('shows a shared copy read-only', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      json({
        title: 'Төлөвлөгөө',
        created_at: '2026-12-20T00:00:00Z',
        messages: [
          { role: 'user', content: 'Сайн уу' },
          { role: 'assistant', content: 'Сайн **байна**' },
        ],
      }),
    );
    at('abc');
    expect(await screen.findByRole('heading', { name: 'Төлөвлөгөө' })).toBeInTheDocument();
    expect(screen.getByText('байна').tagName).toBe('STRONG');
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('says when a link no longer opens', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ code: 'no_such_share', error: 'no such share' }, 404));
    at('gone');
    expect(await screen.findByRole('alert')).toHaveTextContent('Энэ линк хүчингүй болсон');
  });
});
