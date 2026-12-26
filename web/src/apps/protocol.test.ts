import { frameURL, ownSite, parse, safeNext } from './protocol';

describe('the tab wire', () => {
  const frame = {};
  const call = { nexus: 'app', v: 1, id: 'm1_x', method: 'setTitle', params: { title: 'Hi' } };

  it('answers only the window it framed, on the origin it framed', () => {
    expect(parse({ data: call, origin: 'https://app.example.mn', source: frame as Window }, frame, 'https://app.example.mn')).toEqual({
      id: 'm1_x',
      method: 'setTitle',
      params: { title: 'Hi' },
    });
    expect(parse({ data: call, origin: 'https://evil.example', source: frame as Window }, frame, 'https://app.example.mn')).toBeNull();
    expect(parse({ data: call, origin: 'https://app.example.mn', source: {} as Window }, frame, 'https://app.example.mn')).toBeNull();
    expect(
      parse({ data: { ...call, method: 'readCookies' }, origin: 'https://app.example.mn', source: frame as Window }, frame, 'https://app.example.mn'),
    ).toBeNull();
    expect(
      parse({ data: { ...call, nexus: 'miniapp' }, origin: 'https://app.example.mn', source: frame as Window }, frame, 'https://app.example.mn'),
    ).toBeNull();
  });

  it('never frames the deployment’s own site', () => {
    expect(ownSite('https://loyalty.example.mn/x', 'nexus.example.mn')).toBe(true);
    expect(ownSite('https://nexus.example.mn/x', 'nexus.example.mn')).toBe(true);
    expect(ownSite('not a url', 'nexus.example.mn')).toBe(true);
    expect(ownSite('https://shop.other.mn/', 'nexus.example.mn')).toBe(false);
  });

  it('puts the token in the fragment, never the query', () => {
    const url = new URL(frameURL('https://app.example.mn/start?a=1', 'https://nexus.example.mn', 'tok', 'soft'));
    expect(url.search).toBe('?a=1');
    expect(new URLSearchParams(url.hash.slice(1)).get('nexus_launch')).toBe('tok');
    expect(new URLSearchParams(url.hash.slice(1)).get('nexus_look')).toBe('soft');
  });

  it('goes back after sign-in only to this origin', () => {
    expect(safeNext('/oauth2/auth?client_id=x')).toBe('/oauth2/auth?client_id=x');
    for (const bad of ['https://evil.example', '//evil.example', '/\\evil.example', '/\t/evil.example', '/\n/evil.example', '/%09/x\r', null, ''])
      expect(safeNext(bad)).toBe('/');
  });
});
