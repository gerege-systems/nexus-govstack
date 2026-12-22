import { useEffect, useRef } from 'react';
import { useAtomValue } from 'jotai';
import { langAtom } from '../lib/i18n';
import { writeEIDSession } from './eidSession';

type Widget = { open: () => void; destroy: () => void };
type EIDLoginGlobal = { mount: (el: HTMLElement, options: Record<string, unknown>) => Widget };
declare global {
  interface Window {
    EIDLogin?: EIDLoginGlobal;
  }
}

let loading: Promise<EIDLoginGlobal> | null = null;

/** loadWidget adds e-ID Mongolia's login widget (public/eid-login.js) once. */
function loadWidget(): Promise<EIDLoginGlobal> {
  if (window.EIDLogin) return Promise.resolve(window.EIDLogin);
  loading ??= new Promise((resolve, reject) => {
    const script = document.createElement('script');
    script.src = '/eid-login.js';
    script.async = true;
    script.onload = () => (window.EIDLogin ? resolve(window.EIDLogin) : reject(new Error('eid-login.js did not load')));
    script.onerror = () => {
      loading = null;
      reject(new Error('eid-login.js did not load'));
    };
    document.head.appendChild(script);
  });
  return loading;
}

/**
 * EIDButton is the «e-ID-аар нэвтрэх» button, drawn by e-ID Mongolia's login
 * widget, the one script any relying party includes, as the Nexus platform
 * uses it. Its dialog shows the QR code with its verification code at once,
 * offers a registration number instead, and on a phone hands the session to
 * the e-ID app, which comes back to /auth/eid/callback (EIDReturn). Every call
 * goes to this API's /auth/eid/* routes; the relying party's secret stays there.
 */
export function EIDButton({ next = '/', onSignedIn }: { next?: string; onSignedIn: () => void }) {
  const lang = useAtomValue(langAtom);
  const host = useRef<HTMLDivElement>(null);
  // Read when the widget calls back: a remount closes a dialog somebody is scanning.
  const done = useRef(onSignedIn);
  const nextRef = useRef(next);
  useEffect(() => {
    done.current = onSignedIn;
    nextRef.current = next;
  }, [onSignedIn, next]);

  useEffect(() => {
    let widget: Widget | null = null;
    let gone = false;
    void loadWidget().then((w) => {
      if (gone || !host.current) return;
      widget = w.mount(host.current, {
        api: '/api/v1',
        lang,
        mePath: '/me',
        // Registering an organisation at sign-in is the Nexus platform's, not this API's.
        organisations: false,
        onStart: (session: { session_id: string }) => writeEIDSession(session.session_id, nextRef.current),
        onSuccess: () => done.current(),
      });
    });
    return () => {
      gone = true;
      widget?.destroy();
    };
  }, [lang]);

  // As tall as the other buttons of the sign-in card.
  return <div ref={host} className="w-full [--eid-btn-h:48px] [&_.eidw-btn]:w-full" data-testid="eid-button" />;
}
