import { renews, share } from './plan';

describe('plan', () => {
  it('renews on the first of next month in Ulaanbaatar', () => {
    expect(renews(new Date('2026-12-20T00:00:00Z'))).toBe('2027.01.01');
    // 31 May 20:00 UTC is already 1 June in Ulaanbaatar.
    expect(renews(new Date('2026-05-31T20:00:00Z'))).toBe('2026.07.01');
  });

  it('gives the share of a limit, none when there is no limit', () => {
    expect(share({ metric: 'ai_calls', max: 200, used: 13 })).toBe(6);
    expect(share({ metric: 'ai_calls', max: 10, used: 40 })).toBe(100);
    expect(share({ metric: 'ai_calls', max: null, used: 40 })).toBeNull();
  });
});
