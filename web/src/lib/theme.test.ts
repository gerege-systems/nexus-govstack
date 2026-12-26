import { apply, applyLook, dark, look } from './theme';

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

  it('wears the person’s look, then the platform’s, and never an unknown one', () => {
    applyLook('', 'soft');
    expect(look()).toBe('soft');
    applyLook('bold', 'soft');
    expect(look()).toBe('bold');
    applyLook('', undefined);
    expect(look()).toBe('soft');
    localStorage.clear();
    applyLook('gone', undefined);
    expect(document.documentElement.dataset.look).toBe('bold');
  });
});
