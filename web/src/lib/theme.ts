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

/**
 * looks are the designs a platform can wear, each light and dark: bold is the
 * one in styles.css, soft (soft.css) the one of docs.nexus.gerege.net. A new
 * one is a name here, a style sheet, its half for the blocks
 * (backend/pkg/blocksdk/look) and the options of the setting brand.look.
 */
export const looks = ['bold', 'soft'] as const;
export type Look = (typeof looks)[number];
export const isLook = (value: unknown): value is Look => looks.some((l) => l === value);

/** lookAtom is the person's own choice; empty is the platform's. */
export const lookAtom = atomWithStorage<Look | ''>('nexus.look', '');

const PLATFORMS = 'nexus.look.platform';

/**
 * applyLook dresses the page in the person's choice, or in the platform's. The
 * platform's is kept in the browser, so that the next page does not start in
 * another look while the server is asked.
 */
export function applyLook(own: unknown, platforms: unknown) {
  if (isLook(platforms)) localStorage.setItem(PLATFORMS, platforms);
  const kept = localStorage.getItem(PLATFORMS);
  document.documentElement.dataset.look = isLook(own) ? own : isLook(kept) ? kept : 'bold';
}

/** look is what the page wears now. */
export const look = (): Look => (document.documentElement.dataset.look === 'soft' ? 'soft' : 'bold');
