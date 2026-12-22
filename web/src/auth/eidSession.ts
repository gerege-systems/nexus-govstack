/**
 * Which e-ID session this browser started, and where the sign-in was headed.
 *
 * localStorage rather than sessionStorage: on a phone the e-ID app hands the
 * browser back in a new tab, and the return page (EIDReturn) asks "did this
 * browser start this session", which only an origin-wide store can answer.
 */
const KEY = 'nexus.eid.session';

export type EIDSessionNote = { sessionId: string; next: string };

export function writeEIDSession(sessionId: string, next: string): void {
  try {
    localStorage.setItem(KEY, JSON.stringify({ session_id: sessionId, next }));
  } catch {
    // Storage blocked: the starting tab still finishes the sign-in itself.
  }
}

export function readEIDSession(): EIDSessionNote | null {
  try {
    const parsed = JSON.parse(localStorage.getItem(KEY) ?? 'null') as { session_id?: unknown; next?: unknown } | null;
    if (!parsed || typeof parsed.session_id !== 'string' || !parsed.session_id) return null;
    return { sessionId: parsed.session_id, next: typeof parsed.next === 'string' ? parsed.next : '/' };
  } catch {
    return null;
  }
}

export function clearEIDSession(): void {
  try {
    localStorage.removeItem(KEY);
  } catch {
    // Nothing to clear.
  }
}
