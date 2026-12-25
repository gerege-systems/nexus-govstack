import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Security } from './Security';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

const route = (routes: Record<string, () => Response>) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const key = `${init?.method ?? 'GET'} ${String(input)}`;
    return routes[key]?.() ?? new Response(null, { status: 404 });
  });

describe('Security', () => {
  it('sets up an authenticator app and shows the recovery codes once', async () => {
    const fetch = route({
      'GET /api/v1/me/authentication/passkeys': () => json({ passkeys: [] }),
      'GET /api/v1/me/authentication/totp': () => json({ enabled: false, recovery_codes_remaining: 0 }),
      'POST /api/v1/me/authentication/totp/setup': () => json({ secret: 'JBSWY3DPEHPK3PXP', otpauth_uri: 'otpauth://totp/x' }),
      'POST /api/v1/me/authentication/totp/confirm': () => json({ enabled: true, recovery_codes: ['aaaa-bbbb', 'cccc-dddd'] }),
    });
    renderWith(<Security />);
    await userEvent.click(await screen.findByRole('button', { name: 'Тохируулах' }));
    expect(await screen.findByText('JBSWY3DPEHPK3PXP')).toBeInTheDocument();
    await userEvent.type(screen.getByLabelText('6 оронтой код'), '123456');
    await userEvent.click(screen.getByRole('button', { name: 'Баталгаажуулах' }));
    expect(await screen.findByText('aaaa-bbbb')).toBeInTheDocument();
    const sent = fetch.mock.calls.find(([u]) => u === '/api/v1/me/authentication/totp/confirm');
    expect(JSON.parse(String(sent?.[1]?.body))).toEqual({ code: '123456' });
  });

  it('says when the deployment has the authenticator app switched off', async () => {
    route({
      'GET /api/v1/me/authentication/passkeys': () => json({ passkeys: [] }),
      'GET /api/v1/me/authentication/totp': () => json({ enabled: false, recovery_codes_remaining: 0 }),
      'POST /api/v1/me/authentication/totp/setup': () => json({ code: 'sign_in_method_disabled', error: 'off' }, 403),
    });
    renderWith(<Security />);
    await userEvent.click(await screen.findByRole('button', { name: 'Тохируулах' }));
    expect(await screen.findByText('Энэ арга энэ платформ дээр унтраалттай.')).toBeInTheDocument();
  });

  it('offers to sign in again when the session is too old, and comes back here', async () => {
    const assign = vi.fn();
    vi.spyOn(window, 'location', 'get').mockReturnValue({ ...window.location, href: 'https://nexus.example/settings/security', assign } as Location);
    const fetch = route({
      'GET /api/v1/me/authentication/passkeys': () => json({ passkeys: [] }),
      'GET /api/v1/me/authentication/totp': () => json({ enabled: false, recovery_codes_remaining: 0 }),
      'POST /api/v1/me/authentication/totp/setup': () => json({ code: 'fresh_sign_in_required', error: 'x' }, 403),
      'POST /api/v1/auth/logout': () => new Response(null, { status: 204 }),
    });
    renderWith(<Security />);
    await userEvent.click(await screen.findByRole('button', { name: 'Тохируулах' }));
    await userEvent.click(await screen.findByRole('button', { name: 'Дахин нэвтрэх' }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/login?again=1&next=%2Fsettings%2Fsecurity'));
    expect(fetch.mock.calls.some(([u]) => u === '/api/v1/auth/logout')).toBe(true);
  });
});
