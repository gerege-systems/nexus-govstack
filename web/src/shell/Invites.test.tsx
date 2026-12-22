import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { json, renderWith } from '../test/render';
import { Invites } from './Invites';

afterEach(() => vi.restoreAllMocks());

const offer = { id: 'i1', workspace_id: 'w9', workspace: 'Гэрэгэ', role: 'member', invited_by: 'Бат', expires_at: '2026-12-24T00:00:00Z' };

describe('Invites', () => {
  it('shows nothing when nobody invited the person', async () => {
    const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(json({ invitations: [] }));
    const { container } = renderWith(<Invites onJoined={vi.fn()} />);
    await vi.waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  it('joins the team that invited the person', async () => {
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation(async (_, init) => (init?.method === 'POST' ? json({ status: 'accepted' }) : json({ invitations: [offer] })));
    const joined = vi.fn().mockResolvedValue(undefined);
    renderWith(<Invites onJoined={joined} />);
    expect(await screen.findByText('Бат таныг Гэрэгэ багт Гишүүн эрхтэй урьсан.')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Нэгдэх' }));
    await vi.waitFor(() => expect(joined).toHaveBeenCalledWith('w9'));
    expect(fetch).toHaveBeenCalledWith('/api/v1/me/invitations/i1', expect.objectContaining({ method: 'POST', body: '{"accept":true}' }));
  });

  it('declines, and says so when it fails', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (_, init) =>
      init?.method === 'POST' ? json({ error: 'no such invitation' }, 404) : json({ invitations: [offer] }),
    );
    const joined = vi.fn();
    renderWith(<Invites onJoined={joined} />);
    await userEvent.click(await screen.findByRole('button', { name: 'Татгалзах' }));
    expect(await screen.findByRole('alert')).toBeInTheDocument();
    expect(joined).not.toHaveBeenCalled();
  });
});
