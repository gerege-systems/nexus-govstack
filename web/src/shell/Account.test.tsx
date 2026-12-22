import { describe, expect, it, vi } from 'vitest';
import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { Me } from '../lib/types';
import { useLocation } from 'react-router';
import { json, renderWith } from '../test/render';
import { Account, initials } from './Account';

const me: Me = {
  id: 'u1',
  name: 'Бат Болд',
  email: 'bat@example.mn',
  workspace_id: 'w1',
  workspace_name: '',
  workspace_type: 'personal',
  is_admin: true,
  administers: false,
};

afterEach(() => vi.restoreAllMocks());

describe('Account', () => {
  it('shows initials from the name, or from the address when there is none', () => {
    expect(initials(me)).toBe('ББ');
    expect(initials({ name: '', email: 'dev@example.mn' })).toBe('DE');
  });

  it('opens a menu with the address and signing out, and closes on Escape', async () => {
    const out = vi.fn();
    renderWith(<Account me={me} onSignOut={out} />);
    const chip = screen.getByRole('button', { expanded: false });
    await userEvent.click(chip);
    expect(screen.getByRole('menu')).toBeInTheDocument();
    expect(screen.getByText('bat@example.mn')).toBeInTheDocument();
    expect(screen.getByRole('menuitem', { name: /Тохиргоо/ })).toHaveAttribute('href', '/settings/general');
    expect(screen.queryByRole('menuitem', { name: /Удирдлага|Administration/ })).toBeNull();
    await userEvent.keyboard('{Escape}');
    expect(screen.queryByRole('menu')).toBeNull();
    expect(chip).toHaveFocus();
    await userEvent.click(chip);
    await userEvent.click(screen.getByRole('menuitem', { name: /Гарах|Sign out/ }));
    expect(out).toHaveBeenCalledOnce();
  });

  it("shows this month's AI use against the workspace's limit", async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (u) =>
      String(u).endsWith('/workspace/plan')
        ? json({ hard: false, limits: [{ metric: 'ai_calls', max: 200, used: 13 }], actions_this_month: 0 })
        : json({ items: [] }),
    );
    renderWith(<Account me={me} onSignOut={() => undefined} />);
    await userEvent.click(screen.getByRole('button', { expanded: false }));
    expect(await screen.findByRole('menuitem', { name: /6%/ })).toHaveAttribute('href', '/settings/usage');
  });

  it('opens the settings on ⌘,', async () => {
    renderWith(
      <>
        <Account me={me} onSignOut={() => undefined} />
        <Where />
      </>,
    );
    await userEvent.keyboard('{Meta>},{/Meta}');
    expect(screen.getByTestId('where')).toHaveTextContent('/settings/general');
  });

  it('marks the connectors when one needs signing in again', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () =>
      json({ items: [{ id: 'x', kind: 'catalog', auth: 'oauth', name: 'X', description: '', installed: true, connected: false, enabled: true }] }),
    );
    renderWith(<Account me={me} onSignOut={() => undefined} />);
    expect(await screen.findByRole('link', { name: 'Холболтууд: Нэвтрэх шаардлагатай' })).toHaveAttribute('href', '/settings/connectors');
  });

  it('offers the administration only to an administrator of the deployment', async () => {
    renderWith(<Account me={{ ...me, administers: true }} onSignOut={() => undefined} />);
    await userEvent.click(screen.getByRole('button', { expanded: false }));
    expect(screen.getByRole('menuitem', { name: /Удирдлага|Administration/ })).toHaveAttribute('href', '/admin');
  });
});

function Where() {
  return <p data-testid="where">{useLocation().pathname}</p>;
}
