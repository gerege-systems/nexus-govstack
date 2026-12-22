import { screen } from '@testing-library/react';
import { Admin } from './Admin';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

describe('Admin', () => {
  it('sends an administrator who signed in with a password alone to add a second factor', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ code: 'second_factor_required', error: 'x' }, 403));
    renderWith(<Admin />, '/admin');
    expect(await screen.findByRole('link', { name: 'Хамгаалалт нэмэх' }, { timeout: 3000 })).toHaveAttribute('href', '/settings/security');
    expect(screen.queryByText('Администраторууд', { selector: 'h2' })).toBeNull();
  });
});
