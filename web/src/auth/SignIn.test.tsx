import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { SignIn } from './SignIn';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

/** A fetch that answers the sign-in methods from `methods`, and everything else from `rest` in turn. */
function serve(methods: Record<string, boolean | string>, ...rest: Response[]) {
  return vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
    if (String(input).endsWith('/auth/sso/config')) return Promise.resolve(json(methods));
    const next = rest.length > 1 ? rest.shift() : rest[0];
    return Promise.resolve(next ? next.clone() : json({}));
  });
}

const allOn = { eid_login: true, username_login: true, passkey_login: true };

describe('SignIn', () => {
  it('offers only the provider where one signs people in', async () => {
    window.history.replaceState(null, '', '/login?again=1&sso_error=no_account');
    serve({
      enabled: true,
      provider_name: 'sso.example.mn',
      start_url: 'https://nexus.example.mn/api/v1/auth/sso/start',
      local_login: false,
      eid_login: true,
      passkey_login: true,
      username_login: true,
    });
    renderWith(<SignIn onSignedIn={() => undefined} next="/settings" />);
    const link = await screen.findByRole('link', { name: 'sso.example.mn-ээр нэвтрэх' });
    expect(link).toHaveAttribute('href', 'https://nexus.example.mn/api/v1/auth/sso/start?next=%2Fsettings&again=1');
    expect(screen.getByRole('alert')).toHaveTextContent('бүртгэл алга');
    expect(screen.queryByTestId('eid-button')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Нууц үг')).not.toBeInTheDocument();
    window.history.replaceState(null, '', '/');
  });

  it('is a front page with one button where the provider signs everybody in', async () => {
    serve({ enabled: true, provider_name: 'sso.example.mn', start_url: '/api/v1/auth/sso/start', local_login: false });
    renderWith(<SignIn onSignedIn={() => undefined} next="/settings" />);
    const link = await screen.findByRole('link', { name: 'sso.example.mn-ээр нэвтрэх' });
    expect(link).toHaveAttribute('href', '/api/v1/auth/sso/start?next=%2Fsettings');
    expect(screen.getByRole('heading', { name: 'Тавтай морил' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Нэвтрэх/ })).not.toBeInTheDocument();
  });

  it('offers e-ID alone until an administrator turns the others on', async () => {
    serve({ eid_login: true, username_login: false, passkey_login: false });
    renderWith(<SignIn onSignedIn={() => undefined} />);
    expect(await screen.findByTestId('eid-button')).toBeInTheDocument();
    // Let the methods answer, then check nothing else appeared.
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByLabelText('Нууц үг')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Passkey-ээр нэвтрэх' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Dev нэвтрэлт (зөвхөн локал)' })).not.toBeInTheDocument();
  });

  it('shows the passkey and the password once they are on', async () => {
    serve(allOn);
    renderWith(<SignIn onSignedIn={() => undefined} />);
    expect(await screen.findByLabelText('Нууц үг')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Passkey-ээр нэвтрэх' })).toBeInTheDocument();
  });

  it('offers the development sign-in only where the server does', async () => {
    const signedIn = vi.fn();
    const fetch = serve({ eid_login: true, dev_login: true }, json({ ok: true }));
    renderWith(<SignIn onSignedIn={signedIn} />);
    await userEvent.click(await screen.findByRole('button', { name: 'Dev нэвтрэлт (зөвхөн локал)' }));
    expect(signedIn).toHaveBeenCalled();
    expect(fetch.mock.calls.some(([url]) => String(url).endsWith('/auth/dev-login'))).toBe(true);
  });

  it('asks for the second factor when the account has one', async () => {
    const signedIn = vi.fn();
    const fetch = serve(allOn, json({ second_factor_required: true, challenge: 'ch' }), json({ ok: true }));
    renderWith(<SignIn onSignedIn={signedIn} />);
    await userEvent.type(await screen.findByLabelText('Имэйл эсвэл нэвтрэх нэр'), 'bat');
    await userEvent.type(screen.getByLabelText('Нууц үг'), 'secret');
    await userEvent.click(screen.getByRole('button', { name: 'Нэвтрэх' }));
    await userEvent.type(await screen.findByLabelText('Баталгаажуулах код (6 оронтой)'), '123456');
    await userEvent.click(screen.getByRole('button', { name: 'Нэвтрэх' }));
    expect(signedIn).toHaveBeenCalled();
    const second = fetch.mock.calls.find(([url]) => String(url).endsWith('/auth/login/second-factor'));
    expect(JSON.parse(String(second?.[1]?.body))).toEqual({ challenge: 'ch', code: '123456' });
  });

  it('says a refused password in the person’s language', async () => {
    serve(allOn, json({ error: 'invalid credentials' }, 401));
    renderWith(<SignIn onSignedIn={() => undefined} />);
    await userEvent.type(await screen.findByLabelText('Имэйл эсвэл нэвтрэх нэр'), 'bat');
    await userEvent.type(screen.getByLabelText('Нууц үг'), 'x');
    await userEvent.click(screen.getByRole('button', { name: 'Нэвтрэх' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Нэвтрэх нэр эсвэл нууц үг буруу байна.');
  });
});
