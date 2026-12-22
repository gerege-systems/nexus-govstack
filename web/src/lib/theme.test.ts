import { apply, dark } from './theme';

describe('theme', () => {
  it('puts the choice on <html>', () => {
    apply('dark');
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(dark()).toBe(true);
    apply('light');
    expect(dark()).toBe(false);
    apply('system');
    expect(document.documentElement.dataset.theme).toBeUndefined();
  });
});
