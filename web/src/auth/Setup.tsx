import { useCallback, useEffect, useRef, useState } from 'react';
import { useSetAtom } from 'jotai';
import { QRCodeSVG } from 'qrcode.react';
import { errorText, langAtom, useT } from '../lib/i18n';
import { request } from '../lib/api';

/** What /auth/eid/start answers for a QR sign-in. */
type Started = {
  session_id: string;
  flow_token: string;
  verification_code: string;
  device_link_url?: string;
  device_link?: string;
  qr_refresh?: boolean;
};

type Phase = 'checking' | 'closed' | 'no_code' | 'scan' | 'claiming' | 'expired' | 'failed';

/** The setup link's code travels in the fragment, so no server or proxy log ever sees it. */
const stored = 'nexus.setup';
function takeCode(): string {
  const fromLink = decodeURIComponent(window.location.hash.replace(/^#/, '')).trim();
  if (fromLink) {
    sessionStorage.setItem(stored, fromLink);
    window.history.replaceState(null, '', window.location.pathname);
    return fromLink;
  }
  return sessionStorage.getItem(stored) ?? '';
}

const QR_REFRESH = 1000;
const POLL = 2000;

/**
 * Setup is the first administrator's page (backend admin/setup.go). It opens
 * from the link the server logs while nobody administers the deployment, shows
 * an e-ID QR code at once, and makes whoever signs in with it the deployment's
 * administrator; a password and passkeys are added afterwards, in Settings.
 */
export function Setup() {
  const t = useT();
  const setLang = useSetAtom(langAtom);
  const [code] = useState(takeCode);
  const [phase, setPhase] = useState<Phase>('checking');
  const [error, setError] = useState('');
  const [started, setStarted] = useState<Started | null>(null);
  const [frame, setFrame] = useState('');
  const stop = useRef<AbortController | null>(null);

  const claim = useCallback(async () => {
    setPhase('claiming');
    try {
      await request('POST', '/setup/claim', { code });
      sessionStorage.removeItem(stored);
      window.location.assign('/admin');
    } catch (err) {
      setError(errorText(t, err));
      setPhase('failed');
    }
  }, [code, t]);

  const begin = useCallback(async () => {
    stop.current?.abort();
    const ctl = new AbortController();
    stop.current = ctl;
    setError('');
    setStarted(null);
    setPhase('scan');
    try {
      const s = await request<Started>('POST', '/auth/eid/start', undefined, ctl.signal);
      setStarted(s);
      setFrame(s.device_link_url ?? '');
      for (;;) {
        await new Promise((r) => setTimeout(r, POLL));
        if (ctl.signal.aborted) return;
        const { state } = await request<{ state?: string }>(
          'POST',
          '/auth/eid/poll',
          { session_id: s.session_id, flow_token: s.flow_token },
          ctl.signal,
          // Lets this sign-in open the first account even in private mode (backend admin.SetupAdmits).
          { 'X-Nexus-Setup': code },
        );
        if (state === 'COMPLETE') {
          ctl.abort();
          await claim();
          return;
        }
        if (state && state !== 'RUNNING') {
          setPhase('expired');
          return;
        }
      }
    } catch (err) {
      if ((err as Error).name === 'AbortError') return;
      setError(errorText(t, err));
      setPhase('failed');
    }
  }, [claim, code, t]);

  // Is the page still open? Then straight to the QR code.
  useEffect(() => {
    let live = true;
    request<{ open: boolean }>('GET', '/setup')
      .then(({ open }) => {
        if (!live) return;
        if (!open) setPhase('closed');
        else if (!code) setPhase('no_code');
        else void begin();
      })
      .catch((err: unknown) => {
        if (!live) return;
        setError(errorText(t, err));
        setPhase('failed');
      });
    return () => {
      live = false;
      stop.current?.abort();
    };
    // Once, on arrival.
  }, []);

  // A v3 QR code is redrawn every second; a photo of it is stale before it is relayed.
  useEffect(() => {
    if (phase !== 'scan' || !started?.qr_refresh) return;
    const id = setInterval(() => {
      request<{ device_link_url: string }>('POST', '/auth/eid/qr', { session_id: started.session_id, flow_token: started.flow_token })
        .then((r) => r.device_link_url && setFrame(r.device_link_url))
        .catch(() => undefined); // 404: keep the frame we have
    }, QR_REFRESH);
    return () => clearInterval(id);
  }, [phase, started]);

  const phone = typeof navigator !== 'undefined' && /Android|iPhone|iPad/i.test(navigator.userAgent);

  return (
    <main className="flex min-h-full items-center justify-center p-4">
      <div className="w-full max-w-md rounded-2xl border border-line bg-card p-6 shadow-sm">
        <div className="mb-5 flex items-start justify-between gap-2">
          <div>
            <h1 className="text-2xl font-bold">{t('setup.title')}</h1>
            <p className="mt-1 text-ink-muted">{t('setup.lede')}</p>
          </div>
          <button type="button" className="shrink-0 text-sm text-ink-subtle hover:text-ink" onClick={() => setLang((l) => (l === 'mn' ? 'en' : 'mn'))}>
            {t('common.lang')}
          </button>
        </div>

        {phase === 'checking' && <p className="text-ink-muted">{t('setup.checking')}</p>}

        {phase === 'closed' && (
          <div role="status" className="space-y-3">
            <p>{t('setup.closed')}</p>
            <a href="/" className="inline-block rounded-xl bg-primary px-4 py-2.5 font-semibold text-white hover:bg-primary-strong">
              {t('setup.home')}
            </a>
          </div>
        )}

        {phase === 'no_code' && <p role="alert">{t('setup.no_code')}</p>}

        {phase === 'scan' && (
          <div className="flex flex-col items-center text-center">
            {frame ? (
              <div className="rounded-xl bg-white p-3" data-testid="setup-qr">
                <QRCodeSVG value={frame} size={232} level="M" marginSize={0} />
              </div>
            ) : (
              <div className="grid size-[256px] place-items-center rounded-xl bg-muted text-ink-muted">{t('setup.checking')}</div>
            )}
            <p className="mt-4">{t('setup.scan')}</p>
            {started && (
              <p className="mt-2 text-ink-muted">
                {t('setup.code_hint')} <span className="text-xl font-bold tracking-widest text-ink">{started.verification_code}</span>
              </p>
            )}
            {phone && started?.device_link && (
              <a href={started.device_link} className="mt-4 rounded-xl bg-primary px-4 py-2.5 font-semibold text-white hover:bg-primary-strong">
                {t('setup.open_app')}
              </a>
            )}
          </div>
        )}

        {phase === 'claiming' && (
          <p role="status" className="text-center">
            {t('setup.claiming')}
          </p>
        )}

        {(phase === 'expired' || phase === 'failed') && (
          <div className="space-y-3">
            <p role="alert" className="text-danger">
              {phase === 'expired' ? t('setup.expired') : error}
            </p>
            <button type="button" onClick={() => void begin()} className="rounded-xl border border-line-strong px-4 py-2.5 font-semibold hover:bg-muted">
              {t('setup.retry')}
            </button>
          </div>
        )}

        <p className="mt-6 border-t border-line pt-4 text-sm text-ink-subtle">{t('setup.after')}</p>
      </div>
    </main>
  );
}
