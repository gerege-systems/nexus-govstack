const stored = 'nexus.share';

/**
 * takeShareToken is the token of the share the link in the address bar opens.
 *
 * It travels in the fragment (/s#token), which no server or proxy log ever
 * sees, and waits in this tab's storage while the person signs in. A link made
 * before that carried it in the path (/s/token); it still opens, and the path
 * is rewritten at once.
 */
export function takeShareToken(): string {
  const { pathname, hash } = window.location;
  const token = hash.slice(1) || pathname.replace(/^\/s\/?/, '');
  if (!token) return sessionStorage.getItem(stored) ?? '';
  sessionStorage.setItem(stored, token);
  if (pathname !== '/s') window.history.replaceState(window.history.state, '', `/s#${token}`);
  return token;
}
