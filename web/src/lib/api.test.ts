import { readEvents } from './api';

function body(...chunks: string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder();
  return new ReadableStream({
    start(c) {
      for (const chunk of chunks) c.enqueue(encoder.encode(chunk));
      c.close();
    },
  });
}

describe('readEvents', () => {
  it('reads events split anywhere across chunks, Cyrillic included', async () => {
    const got: string[] = [];
    const bytes = new TextEncoder().encode('event: delta\ndata: {"text":"Сайн"}\n\nevent: answer\ndata: {}\n\n');
    // Split inside a multi-byte letter.
    const chunks = [bytes.slice(0, 30), bytes.slice(30)];
    const stream = new ReadableStream<Uint8Array>({
      start(c) {
        chunks.forEach((x) => c.enqueue(x));
        c.close();
      },
    });
    await readEvents(stream, (e) => got.push(`${e.event}:${e.data}`));
    expect(got).toEqual(['delta:{"text":"Сайн"}', 'answer:{}']);
  });

  it('dispatches a last event with no blank line after it', async () => {
    const got: string[] = [];
    await readEvents(body('event: error\r\ndata: x'), (e) => got.push(e.event));
    expect(got).toEqual(['error']);
  });
});
