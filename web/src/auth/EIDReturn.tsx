import { useEffect, useState } from 'react';
import { request } from '../lib/api';
import { safeNext } from '../apps/protocol';
import { useT } from '../lib/i18n';
import { clearEIDSession, readEIDSession } from './eidSession';

// The e-ID app adds a verifier to the return address after an approval on the same phone.
const VERIFIER = /^[A-Za-z0-9_-]{16,128}$/;

type Ending = 'missing' | 'elsewhere' | 'expired' | 'refused';

/**
 * EIDReturn is /auth/eid/callback, where the e-ID app sends a phone back after
 * the person approves there. It finishes only a session this browser started
 * (the e-ID widget noted it): finishing any session id a link carried would sign
 * the person who clicked it in as whoever sent it. The API ties the session to
 * this browser as well (its flow cookie), so a stranger's id is refused there too.
 */
export function EIDReturn() {
  const t = useT();
  const [ending, setEnding] = useState<Ending | null>(null);
  const [refusal, setRefusal] = useState('');
  // Read once: the address is cleaned at once, and a rerender must not find it empty.
  const [{ sid, verifier }] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    const found = params.get('sessionId') || params.get('session_id');
    const v = params.get('userChallengeVerifier') ?? '';
    if (found) window.history.replaceState(null, '', window.location.pathname);
    return { sid: found, verifier: VERIFIER.test(v) ? v : undefined };
  });

  useEffect(() => {
    const note = readEIDSession();
    const signedIn = () =>
      request('GET', '/me').then(
        () => true,
        () => false,
      );
    const go = (next?: string) => {
      clearEIDSession();
      window.location.replace(safeNext(next ?? '/'));
    };
    if (!sid || !note || note.sessionId !== sid) {
      // Signed in anyway (the starting tab finished it): on to the platform.
      void signedIn().then((yes) => (yes ? go() : setEnding(sid ? 'elsewhere' : 'missing')));
      return;
    }
    let stopped = false;
    let spent = 0;
    const deadline = setTimeout(() => {
      stopped = true;
      setEnding('expired');
    }, 3 * 60 * 1000);
    void (async () => {
      while (!stopped) {
        let pause = 1000;
        try {
          const { state } = await request<{ state?: string }>('POST', '/auth/eid/poll', {
            session_id: sid,
            ...(verifier ? { user_challenge_verifier: verifier } : {}),
          });
          if (stopped) return;
          if (state === 'COMPLETE') return go(note.next);
          if (state && state !== 'RUNNING') {
            clearEIDSession();
            return setEnding('expired');
          }
        } catch (err) {
          if (stopped) return;
          const e = err as { status?: number; code?: string; message?: string };
          if (e.status === 403 && e.code === 'SIGN_IN_REFUSED') {
            clearEIDSession();
            setRefusal(e.message ?? '');
            return setEnding('refused');
          }
          // Spent: the tab that started it finished first, or soon will.
          if (e.status === 403) {
            if (await signedIn()) return go(note.next);
            if (++spent > 3) return setEnding('elsewhere');
          }
          pause = 2000;
        }
        await new Promise((r) => setTimeout(r, pause));
      }
    })();
    return () => {
      stopped = true;
      clearTimeout(deadline);
    };
  }, [sid, verifier]);

  return (
    <main className="flex min-h-full items-center justify-center p-4">
      <div className="w-full max-w-sm rounded-2xl border border-line bg-card p-6 text-center shadow-sm" role="status">
        {ending ? (
          <>
            <p className="font-semibold">{refusal || t(`eidreturn.${ending}`)}</p>
            <a className="mt-4 inline-block text-primary underline" href="/">
              {t('eidreturn.again')}
            </a>
          </>
        ) : (
          <p>{t('eidreturn.wait')}</p>
        )}
      </div>
    </main>
  );
}
