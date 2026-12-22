import { stamp } from './date';

it('writes a moment the Mongolian way, in Ulaanbaatar time', () => {
  expect(stamp('2026-12-19T16:32:00Z')).toBe('2026.12.20 00:32');
});
