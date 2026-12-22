import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Credentials, Settings } from './Settings';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

describe('the deployment’s settings', () => {
  it('saves a change with its reason', async () => {
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (_u, init) =>
      init?.method === 'PUT'
        ? json({ key: 'oauth.redirect_hosts', value: 'open.gerege.mn, app.example.mn' })
        : json({
            settings: [
              {
                key: 'oauth.redirect_hosts',
                kind: 'string',
                default: 'open.gerege.mn',
                description: 'App-ын нэвтрэлт буцааж болох домэйнууд',
                current: 'open.gerege.mn',
                source: 'default',
              },
            ],
          }),
    );
    renderWith(<Settings />);
    const input = await screen.findByLabelText('oauth.redirect_hosts');
    await userEvent.type(input, ', app.example.mn');
    await userEvent.type(screen.getByLabelText('Шалтгаан (заавал)'), 'Хуанли app');
    await userEvent.click(screen.getByRole('button', { name: 'Хадгалах' }));
    const put = fetch.mock.calls.find(([, i]) => i?.method === 'PUT')!;
    expect(put[0]).toBe('/api/v1/admin/settings/oauth.redirect_hosts');
    expect(JSON.parse(String(put[1]?.body))).toEqual({ value: 'open.gerege.mn, app.example.mn', reason: 'Хуанли app' });
  });

  it('never shows a key, only where it comes from and its last characters', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      json({ credentials: [{ name: 'anthropic_api_key', env: 'ANTHROPIC_API_KEY', description: 'Anthropic', source: 'database', hint: 'a1b2' }] }),
    );
    renderWith(<Credentials />);
    expect(await screen.findByText(/…a1b2/)).toBeInTheDocument();
    expect(screen.getByLabelText('anthropic_api_key')).toHaveAttribute('type', 'password');
    expect(screen.getByLabelText('anthropic_api_key')).toHaveValue('');
  });
});
