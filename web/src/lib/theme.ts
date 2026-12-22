import { atomWithStorage } from 'jotai/utils';

export type Theme = 'system' | 'light' | 'dark';

/** themeAtom is the person's choice of light or dark; system follows the device. */
export const themeAtom = atomWithStorage<Theme>('nexus.theme', 'system');

/** apply puts the choice on <html>, where the stylesheet reads it. */
export function apply(theme: Theme) {
  if (theme === 'system') delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = theme;
}

/** dark is whether the page is shown dark now. */
export const dark = () =>
  document.documentElement.dataset.theme === 'dark' ||
  (document.documentElement.dataset.theme !== 'light' && !!window.matchMedia?.('(prefers-color-scheme: dark)').matches);
