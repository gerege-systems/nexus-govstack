import { request } from '../lib/api';

/** Refusals that a new sign-in answers: this one is old, or was made without the account's passkey, e-ID or authenticator app. */
export const needsSignIn = (code: string | null | undefined) => code === 'fresh_sign_in_required' || code === 'second_factor_required';

/** signInAgain ends this session and comes back to this page with a new one. */
export async function signInAgain() {
  const here = new URL(window.location.href);
  here.searchParams.delete('link_error');
  // Signed in still, /login would only send the browser back here (App).
  await request('POST', '/auth/logout').catch(() => undefined);
  window.location.assign(`/login?again=1&next=${encodeURIComponent(here.pathname + here.search + here.hash)}`);
}
