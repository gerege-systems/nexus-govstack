import { speak } from './speech';
import { json } from '../test/render';

afterEach(() => vi.restoreAllMocks());

describe('speak', () => {
  it('asks for speech of the answer and plays what comes back', async () => {
    const play = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal(
      'Audio',
      vi.fn().mockImplementation(function (this: { src: string; play: typeof play; pause: () => void }, src: string) {
        this.src = src;
        this.play = play;
        this.pause = vi.fn();
      }),
    );
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => json({ mime: 'audio/wav', data: 'UklGRg==' }));
    const audio = await speak('Сайн байна уу');
    expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({ text: 'Сайн байна уу' });
    expect(audio.src).toBe('data:audio/wav;base64,UklGRg==');
    expect(play).toHaveBeenCalled();
    vi.unstubAllGlobals();
  });
});
