import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { Connector } from './Connectors';
import { Connectors } from './Connectors';
import { json, renderWith } from '../test/render';

afterEach(() => vi.restoreAllMocks());

const items: Connector[] = [
  { id: 'catalog:notion', kind: 'catalog', auth: 'oauth', name: 'Notion', description: '', installed: false, connected: false, enabled: false },
  { id: 'catalog:linear', kind: 'catalog', auth: 'oauth', name: 'Linear', description: '', installed: true, connected: false, enabled: true },
  { id: 'catalog:browser', kind: 'catalog', auth: 'desktop', name: 'Browser', description: '', installed: false, connected: false, enabled: false },
];

describe('Connectors', () => {
  it('sends the person to the service to sign in, with this page as the way back', async () => {
    const assign = vi.fn();
    vi.spyOn(window, 'location', 'get').mockReturnValue({ ...window.location, origin: 'https://nexus.example', assign } as Location);
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (_input, init) => {
      if ((init?.method ?? 'GET') === 'GET') return json({ items });
      return json({ authorization_url: 'https://notion.example/authorize?x=1' });
    });
    renderWith(<Connectors />);
    expect(await screen.findByRole('heading', { name: 'Анхаарах' })).toBeInTheDocument();
    expect(screen.getAllByText('Нэвтрэх шаардлагатай').length).toBeGreaterThan(0);
    expect(screen.queryByText('Browser')).toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Notion' }));
    await userEvent.click(screen.getByRole('button', { name: 'Холбох: Notion' }));
    const call = fetch.mock.calls.find(([u]) => String(u) === '/api/v1/me/connectors/catalog%3Anotion/connect');
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ redirect: 'https://nexus.example/connectors/callback' });
    await vi.waitFor(() => expect(assign).toHaveBeenCalledWith('https://notion.example/authorize?x=1'));
  });

  it('asks to sign in again where a connector has lapsed', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ items }));
    renderWith(<Connectors />, '/?c=catalog%3Alinear');
    expect(await screen.findByRole('status')).toHaveTextContent('Linear-г үргэлжлүүлэн');
    expect(screen.getByRole('button', { name: 'Дахин холбох' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Устгах: Linear' })).toBeInTheDocument();
  });

  it('adds only a server at an https address', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ items: [] }));
    renderWith(<Connectors />);
    await userEvent.click(await screen.findByRole('button', { name: 'Өөрийн MCP сервер' }));
    await userEvent.type(screen.getByLabelText('Нэр'), 'Mine');
    await userEvent.type(screen.getByLabelText('Хаяг'), 'http://plain.example/mcp');
    expect(screen.getByRole('button', { name: 'Нэмэх' })).toBeDisabled();
  });
});
