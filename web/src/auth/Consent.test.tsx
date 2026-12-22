import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Consent } from './Consent';
import { json, renderWith } from '../test/render';

const prompt = {
  client_id: 'app_cal',
  client_name: 'Calendar',
  redirect_uri: 'https://cal.example.mn/cb',
  scopes: [
    { name: 'openid', title: 'Sign in', title_mn: 'Нэвтрэх', description: '', description_mn: 'Таныг нэвтрүүлнэ', sensitive: false },
    { name: 'phone', title: 'Phone', title_mn: 'Утас', description: '', description_mn: 'Утасны дугаар', sensitive: true },
  ],
  user_name: 'Бат',
  user_email: 'bat@example.mn',
  already_granted: ['openid'],
  dynamically_registered: true,
};

afterEach(() => vi.restoreAllMocks());

describe('Consent', () => {
  beforeEach(() => window.history.replaceState(null, '', '/oauth/consent?client_id=app_cal&scope=openid+phone&state=s1'));

  it('shows who asks, for what, as whom and where it goes next', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(json(prompt));
    renderWith(<Consent />);
    expect(await screen.findByRole('heading')).toHaveTextContent('«Calendar» таны бүртгэлд хандах зөвшөөрөл хүсч байна');
    expect(screen.getByText(/өөрийгөө бүртгүүлсэн/)).toBeInTheDocument();
    expect(screen.getByText(/bat@example.mn/)).toBeInTheDocument();
    expect(screen.getByText(/эмзэг мэдээлэл/)).toBeInTheDocument();
    expect(screen.getByText(/cal\.example\.mn руу шилжинэ/)).toBeInTheDocument();
  });

  it('sends the whole request back with the answer and follows the server', async () => {
    const assign = vi.fn();
    vi.spyOn(window, 'location', 'get').mockReturnValue({ ...window.location, search: window.location.search, assign });
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(json(prompt))
      .mockResolvedValueOnce(json({ redirect_to: 'https://cal.example.mn/cb?code=c&state=s1' }));
    renderWith(<Consent />);
    await userEvent.click(await screen.findByRole('button', { name: 'Зөвшөөрөх' }));
    const body = fetch.mock.calls[1][1]?.body as URLSearchParams;
    expect(body.get('client_id')).toBe('app_cal');
    expect(body.get('state')).toBe('s1');
    expect(body.get('approved')).toBe('true');
    expect(assign).toHaveBeenCalledWith('https://cal.example.mn/cb?code=c&state=s1');
  });
});
