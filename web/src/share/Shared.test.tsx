import { screen } from '@testing-library/react';
import { Route, Routes } from 'react-router';
import { Shared } from './Shared';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

const at = (path: string) => {
  sessionStorage.clear();
  window.history.replaceState(null, '', path);
  return renderWith(
    <Routes>
      <Route path="/s/:token?" element={<Shared />} />
    </Routes>,
    path,
  );
};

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
    at('/s#abc');
    expect(await screen.findByRole('heading', { name: 'Төлөвлөгөө' })).toBeInTheDocument();
    expect(screen.getByText('байна').tagName).toBe('STRONG');
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it.each(['/s#abc', '/s/abc'])('sends the token of %s in the body, never in a URL', async (link) => {
    const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ title: 'Т', created_at: '2026-12-20T00:00:00Z', messages: [] }));
    at(link);
    await screen.findByRole('heading', { name: 'Т' });
    const [url, init] = fetch.mock.calls[0]!;
    expect(String(url)).toBe('/api/v1/shares/open');
    expect(JSON.parse(String(init?.body))).toEqual({ token: 'abc' });
    expect(window.location.pathname + window.location.hash).toBe('/s#abc');
  });

  it('says when a link no longer opens', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ code: 'no_such_share', error: 'no such share' }, 404));
    at('/s#gone');
    expect(await screen.findByRole('alert')).toHaveTextContent('Энэ линк хүчингүй болсон');
  });
});
