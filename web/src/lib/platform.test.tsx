import { screen, waitFor } from '@testing-library/react';
import { App } from '../App';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

const me = {
  id: '1',
  name: 'Дорж',
  email: 'd@example.mn',
  workspace_id: 'w',
  workspace_name: 'w',
  workspace_type: 'personal',
  is_admin: true,
  administers: false,
};

function serve(platform: object, signedIn = true) {
  vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
    const path = String(input);
    if (path.endsWith('/auth/sso/config')) return Promise.resolve(json({ enabled: true, start_url: '/start', local_login: false, ...platform }));
    if (path.endsWith('/me')) return Promise.resolve(signedIn ? json(me) : json({ code: 'unauthenticated' }, 401));
    if (path.endsWith('/sandbox-keys'))
      return Promise.resolve(json({ url: 'https://sandbox.example.mn', blocks: [{ id: 'messaging', available: true, keys: [] }] }));
    return Promise.resolve(json([]));
  });
}

describe('a platform for one thing', () => {
  it('has its own name and opens at its only place', async () => {
    window.history.replaceState(null, '', '/');
    serve({ name: 'Хөгжүүлэгч', places: ['keys'], docs_url: '/docs/' });
    renderWith(<App />);
    expect(await screen.findByRole('heading', { name: 'Туршилтын түлхүүр' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Баримт' })).toHaveAttribute('href', '/docs/');
    expect(screen.queryByRole('link', { name: 'App-ууд' })).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Туслах' })).not.toBeInTheDocument();
    await waitFor(() => expect(document.title).toBe('Хөгжүүлэгч'));
  });

  it('says on its front page what it is for', async () => {
    serve({ name: 'Хөгжүүлэгч', places: ['keys'], docs_url: '/docs/' }, false);
    renderWith(<App />);
    expect(await screen.findByText('Блокуудыг жинхэнэ өгөгдөлгүй турших түлхүүрээ эндээс авна.')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Баримт' })).toHaveAttribute('href', '/docs/');
  });
});
