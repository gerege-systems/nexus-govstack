/*
 * The tab wire: what an app opened as a tab and the shell framing it say to
 * each other over postMessage. public/app-sdk.js is the guest's half and
 * docs/APPS.md the reference. Every message carries `nexus: "app"` so it
 * cannot be confused with other postMessage traffic a page receives.
 */

const PROTOCOL = 'app';
const VERSION = 1;

/** What a guest may ask of the shell in v1. Anything else is dropped. */
const METHODS = ['ready', 'close', 'setTitle', 'openLink', 'getLaunchToken', 'theme'] as const;
type Method = (typeof METHODS)[number];

export type Call = { id: string; method: Method; params: Record<string, unknown> };

const ID = /^[A-Za-z0-9_-]{1,128}$/;

/**
 * parse reads a call out of a message event, or null. The message must come
 * from the very window we framed, that window must still be on the origin we
 * framed (a frame can navigate away), and the envelope must have the one shape
 * we answer.
 */
export function parse(event: Pick<MessageEvent, 'data' | 'origin' | 'source'>, source: unknown, origin: string): Call | null {
  if (!source || event.source !== source || event.origin !== origin) return null;
  const data = event.data as Record<string, unknown> | null;
  if (!data || typeof data !== 'object' || data.nexus !== PROTOCOL || data.v !== VERSION) return null;
  if (typeof data.id !== 'string' || !ID.test(data.id)) return null;
  if (typeof data.method !== 'string' || !(METHODS as readonly string[]).includes(data.method)) return null;
  const params = data.params ?? {};
  if (typeof params !== 'object' || Array.isArray(params)) return null;
  return { id: data.id, method: data.method as Method, params: params as Record<string, unknown> };
}

export function reply(id: string, ok: boolean, value: unknown) {
  return { nexus: PROTOCOL, v: VERSION, id, ok, value };
}

export function event(name: 'theme-changed', payload: unknown) {
  return { nexus: PROTOCOL, v: VERSION, event: name, payload };
}

/** Only links a browser should open for an app: http(s), mailto, tel. */
export function safeLink(value: unknown): string | null {
  if (typeof value !== 'string') return null;
  try {
    const url = new URL(value);
    return ['http:', 'https:', 'mailto:', 'tel:'].includes(url.protocol) ? url.href : null;
  } catch {
    return null;
  }
}

/**
 * ownSite reports whether a launch URL is on this deployment's own site, as far
 * as a browser can tell: the same host, one above or below it, or a sibling
 * under the same parent. Framed with allow-scripts and allow-same-origin, such
 * a page could lift its own sandbox. An unreadable URL counts as ours.
 */
export function ownSite(launch: string, hostname: string): boolean {
  let host = '';
  try {
    host = new URL(launch).hostname.toLowerCase();
  } catch {
    return true;
  }
  const here = hostname.toLowerCase();
  if (host === here || host.endsWith('.' + here) || here.endsWith('.' + host)) return true;
  if (/^[\d.]+$/.test(host) || host.startsWith('[')) return false;
  const parent = host.slice(host.indexOf('.') + 1);
  return parent.includes('.') && parent === here.slice(here.indexOf('.') + 1);
}

/**
 * frameURL is the address the frame loads: the launch URL with the launch token
 * this shell's origin and what it wears in the fragment, which is never sent to a server.
 */
export function frameURL(launch: string, host: string, token?: string, look?: string): string {
  const url = new URL(launch);
  const fragment = new URLSearchParams();
  if (token) fragment.set('nexus_launch', token);
  fragment.set('nexus_host', host);
  if (look) fragment.set('nexus_look', look);
  url.hash = fragment.toString();
  return url.href;
}

/**
 * safeNext is a sign-in's way back: a path on this origin, or '/'. It is
 * resolved the way the browser will resolve it (which drops tabs and line
 * breaks, so "/\t/evil.example" is "//evil.example") and kept only when it
 * lands on this origin.
 */
export function safeNext(next: string | null, origin = window.location.origin): string {
  if (!next || !next.startsWith('/') || /[\\\s]/.test(next)) return '/';
  try {
    const url = new URL(next, origin);
    if (url.origin !== origin) return '/';
    return url.pathname + url.search + url.hash;
  } catch {
    return '/';
  }
}
