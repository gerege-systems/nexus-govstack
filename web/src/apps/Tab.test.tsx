import { act, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Route, Routes } from 'react-router';
import { Tab } from './Tab';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

const open = () =>
  renderWith(
    <Routes>
      <Route path="/apps/:slug" element={<Tab />} />
    </Routes>,
    '/apps/cal',
  );

describe('an app’s tab', () => {
  it('asks for consent first, then frames the app with its token in the fragment', async () => {
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(json({ error: 'consent_required', client_name: 'Calendar', scopes: ['openid'] }, 403))
      .mockResolvedValueOnce(
        json({
          app_id: 'mn.cal',
          name: 'Calendar',
          launch_url: 'https://cal.other.mn/tab',
          origin: 'https://cal.other.mn',
          token: 'tok',
          isolation: 'enforce',
        }),
      );
    open();
    await userEvent.click(await screen.findByRole('button', { name: 'Зөвшөөрөх' }));
    const frame = (await screen.findByTitle('Calendar')) as HTMLIFrameElement;
    expect(fetch.mock.calls[0][0]).toBe('/api/v1/tabs/cal');
    expect(JSON.parse(String(fetch.mock.calls[1][1]?.body))).toEqual({ approve: true });
    expect(frame.src).toContain('#nexus_launch=tok');
    expect(frame.getAttribute('sandbox')).not.toContain('allow-top-navigation');
  });

  it('answers the frame it opened and nobody else', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      json({ app_id: 'mn.cal', name: 'Calendar', launch_url: 'https://cal.other.mn/tab', origin: 'https://cal.other.mn' }),
    );
    open();
    const frame = (await screen.findByTitle('Calendar')) as HTMLIFrameElement;
    const say = (origin: string, source: Window | null) =>
      act(() => {
        window.dispatchEvent(
          new MessageEvent('message', { origin, source, data: { nexus: 'app', v: 1, id: 'm1', method: 'setTitle', params: { title: 'Хуанли' } } }),
        );
      });
    await say('https://evil.example', frame.contentWindow);
    expect(screen.queryByText('Хуанли')).toBeNull();
    await say('https://cal.other.mn', frame.contentWindow);
    expect(await screen.findByText('Хуанли')).toBeInTheDocument();
  });

  it('gives an app at most one fresh launch token per half minute', async () => {
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation(async () =>
        json({ app_id: 'mn.cal', name: 'Calendar', launch_url: 'https://cal.other.mn/tab', origin: 'https://cal.other.mn', token: 'tok' }),
      );
    open();
    const frame = (await screen.findByTitle('Calendar')) as HTMLIFrameElement;
    const ask = (id: string) =>
      act(() => {
        window.dispatchEvent(
          new MessageEvent('message', {
            origin: 'https://cal.other.mn',
            source: frame.contentWindow,
            data: { nexus: 'app', v: 1, id, method: 'getLaunchToken', params: {} },
          }),
        );
      });
    for (let i = 0; i < 20; i++) await ask(`m${i}`);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it('refuses an app on the deployment’s own site', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      json({ app_id: 'a', name: 'Own', launch_url: `${location.origin}/x`, origin: location.origin, isolation: 'enforce' }),
    );
    open();
    expect(await screen.findByRole('alert')).toHaveTextContent('нээж чадсангүй');
  });
});
