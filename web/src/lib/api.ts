/** A refusal or failure from the API: the stable code is what the UI words. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

async function failure(res: Response): Promise<ApiError> {
  let code = '';
  let message = res.statusText;
  try {
    const body = (await res.json()) as { code?: string; error?: string };
    code = body.code ?? '';
    message = body.error ?? message;
  } catch {
    // Not JSON: the status says enough.
  }
  return new ApiError(res.status, code || `http_${res.status}`, message);
}

/** request calls the API on this origin, with the session cookie. */
export async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal, extra?: Record<string, string>): Promise<T> {
  const headers = { ...(body === undefined ? {} : { 'Content-Type': 'application/json' }), ...extra };
  const res = await fetch(`/api/v1${path}`, {
    method,
    credentials: 'same-origin',
    headers: Object.keys(headers).length ? headers : undefined,
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  if (!res.ok) {
    throw await failure(res);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

export type StreamEvent = { event: string; data: string };

/** readEvents parses a Server-Sent Events body, handing each event over as it completes. */
export async function readEvents(body: ReadableStream<Uint8Array>, each: (e: StreamEvent) => void): Promise<void> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  const dispatch = (block: string) => {
    let event = '';
    const data: string[] = [];
    for (const line of block.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim();
      else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''));
    }
    if (data.length > 0) each({ event, data: data.join('\n') });
  };
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true }).replace(/\r\n/g, '\n');
    let cut = buffer.indexOf('\n\n');
    while (cut >= 0) {
      dispatch(buffer.slice(0, cut));
      buffer = buffer.slice(cut + 2);
      cut = buffer.indexOf('\n\n');
    }
  }
  if (buffer.trim()) dispatch(buffer);
}

/** stream POSTs and reads the answer as it is written. */
export async function stream(path: string, body: unknown, each: (e: StreamEvent) => void, signal?: AbortSignal) {
  // The assistant answers in the language the shell is shown in (App sets <html lang>).
  const lang = document.documentElement.lang || 'mn';
  const res = await fetch(`/api/v1${path}${path.includes('?') ? '&' : '?'}lang=${encodeURIComponent(lang)}`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
    body: JSON.stringify(body),
    signal,
  });
  if (!res.ok || !res.body) {
    throw await failure(res);
  }
  await readEvents(res.body, each);
}

/** follow reads what a GET answers as event-stream; 204 is nothing to read. */
export async function follow(path: string, each: (e: StreamEvent) => void, signal?: AbortSignal) {
  const res = await fetch(`/api/v1${path}`, { credentials: 'same-origin', headers: { Accept: 'text/event-stream' }, signal });
  if (res.status === 204) return;
  if (!res.ok || !res.body) {
    throw await failure(res);
  }
  await readEvents(res.body, each);
}
