import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { LinkError } from './LinkError';
import { renderWith } from '../test/render';

describe('LinkError', () => {
  it('says why a link was refused and offers to sign in again', async () => {
    renderWith(<LinkError />, '/profile?link_error=second_factor_required');
    expect(screen.getByRole('alert')).toHaveTextContent('Нууц үгээс гадна passkey, e-ID эсвэл баталгаажуулагч app хэрэгтэй.');
    expect(screen.getByRole('button', { name: 'Дахин нэвтрэх' })).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Хаах' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('offers no sign-in for a refusal one would not answer', () => {
    renderWith(<LinkError />, '/profile?link_error=already_linked_elsewhere');
    expect(screen.getByRole('alert')).toHaveTextContent('Энэ бүртгэл өөр хэрэглэгчтэй холбогдсон байна.');
    expect(screen.queryByRole('button', { name: 'Дахин нэвтрэх' })).not.toBeInTheDocument();
  });

  it('says nothing when no link failed', () => {
    renderWith(<LinkError />, '/profile');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });
});
