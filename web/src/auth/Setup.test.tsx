import { act, screen } from '@testing-library/react';
import { Setup } from './Setup';
import { json, renderWith } from '../test/render';

/** answer routes fetch by path; an unexpected call fails the test. */
function answer(routes: Record<string, () => Response>) {
  return vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const path = String(input).replace('/api/v1', '');
    const reply = routes[path];
    if (!reply) throw new Error(`unexpected call to ${path}`);
    return reply();
  });
}

beforeEach(() => {
  sessionStorage.clear();
  window.history.replaceState(null, '', '/setup');
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('Setup', () => {
  it('shows the e-ID QR code at once and claims the deployment once the citizen approves', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    window.history.replaceState(null, '', '/setup#abc123');
    let polls = 0;
    const fetch = answer({
      '/setup': () => json({ open: true }),
      '/auth/eid/start': () =>
        json({ session_id: 's1', flow_token: 'f1', verification_code: '4821', device_link_url: 'https://eid.example/dl?x=1', qr_refresh: true }),
      '/auth/eid/qr': () => json({ device_link_url: 'https://eid.example/dl?x=2' }),
      '/auth/eid/poll': () => json({ state: ++polls < 2 ? 'RUNNING' : 'COMPLETE' }),
      '/setup/claim': () => new Response(null, { status: 204 }),
    });
    renderWith(<Setup />);

    expect(await screen.findByTestId('setup-qr')).toBeInTheDocument();
    expect(screen.getByText('4821')).toBeInTheDocument();
    // The code left the address bar, and is kept for a reload.
    expect(window.location.hash).toBe('');
    expect(sessionStorage.getItem('nexus.setup')).toBe('abc123');

    await act(() => vi.advanceTimersByTimeAsync(4500));
    const claim = fetch.mock.calls.find(([url]) => String(url).endsWith('/setup/claim'));
    expect(claim).toBeDefined();
    expect(JSON.parse(String(claim![1]?.body))).toEqual({ code: 'abc123' });
    expect(fetch.mock.calls.some(([url]) => String(url).endsWith('/auth/eid/qr'))).toBe(true);
    const poll = fetch.mock.calls.find(([url]) => String(url).endsWith('/auth/eid/poll'));
    expect((poll![1]?.headers as Record<string, string>)['X-Nexus-Setup']).toBe('abc123');
  });

  it('says so when the deployment already has an administrator', async () => {
    window.history.replaceState(null, '', '/setup#abc123');
    answer({ '/setup': () => json({ open: false }) });
    renderWith(<Setup />);
    expect(await screen.findByRole('status')).toHaveTextContent('аль хэдийн тохируулагдсан');
  });

  it('asks for the whole link when it came without its code', async () => {
    answer({ '/setup': () => json({ open: true }) });
    renderWith(<Setup />);
    expect(await screen.findByRole('alert')).toHaveTextContent('бүтэн холбоосоор');
  });

  it('words a wrong code in the person’s language', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    window.history.replaceState(null, '', '/setup#wrong');
    answer({
      '/setup': () => json({ open: true }),
      '/auth/eid/start': () => json({ session_id: 's1', flow_token: 'f1', verification_code: '1', device_link_url: 'x' }),
      '/auth/eid/poll': () => json({ state: 'COMPLETE' }),
      '/setup/claim': () => json({ code: 'setup_code', error: 'bad' }, 403),
    });
    renderWith(<Setup />);
    await screen.findByTestId('setup-qr');
    await act(() => vi.advanceTimersByTimeAsync(2500));
    expect(await screen.findByRole('alert')).toHaveTextContent('Тохиргооны код буруу');
  });
});
