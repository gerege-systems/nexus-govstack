import { useEffect, useRef, useState } from 'react';
import { request } from '../lib/api';

/** LIMIT is how long one recording may run: the server takes about 700 kB of audio. */
const LIMIT = 45_000;

/** base64 is a blob's bytes as base64, which the speech endpoints take. */
async function base64(blob: Blob): Promise<string> {
  const bytes = new Uint8Array(await blob.arrayBuffer());
  let text = '';
  for (let i = 0; i < bytes.length; i += 0x8000) text += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(text);
}

/** canRecord is whether this browser can record the microphone. */
export const canRecord = () => typeof window !== 'undefined' && 'MediaRecorder' in window && !!navigator.mediaDevices?.getUserMedia;

/**
 * useDictation records the microphone and turns it into text (/ai/stt).
 * start asks for the microphone; stop, or LIMIT, ends the recording and
 * hands the words to onText.
 */
export function useDictation(onText: (text: string) => void) {
  const [state, setState] = useState<'idle' | 'recording' | 'working'>('idle');
  const [error, setError] = useState<unknown>(null);
  const recorder = useRef<MediaRecorder | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const deliver = useRef(onText);
  deliver.current = onText;

  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current);
      recorder.current?.stream.getTracks().forEach((track) => track.stop());
    },
    [],
  );

  const stop = () => {
    if (timer.current) clearTimeout(timer.current);
    if (recorder.current?.state === 'recording') recorder.current.stop();
  };

  const start = async () => {
    setError(null);
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      const rec = new MediaRecorder(stream);
      const chunks: Blob[] = [];
      rec.ondataavailable = (e) => chunks.push(e.data);
      rec.onstop = async () => {
        stream.getTracks().forEach((track) => track.stop());
        setState('working');
        try {
          const blob = new Blob(chunks, { type: rec.mimeType });
          const { text } = await request<{ text: string }>('POST', '/ai/stt', { audio: { mime: rec.mimeType, data: await base64(blob) } });
          if (text.trim()) deliver.current(text.trim());
        } catch (err) {
          setError(err);
        } finally {
          setState('idle');
        }
      };
      recorder.current = rec;
      rec.start();
      setState('recording');
      timer.current = setTimeout(stop, LIMIT);
    } catch (err) {
      setError(err);
      setState('idle');
    }
  };

  return { state, error, start, stop };
}

let playing: HTMLAudioElement | null = null;

/** speak reads text aloud (/ai/tts); a second call stops the first. */
export async function speak(text: string): Promise<HTMLAudioElement> {
  playing?.pause();
  // The endpoint takes 16 kB; Cyrillic is two bytes a letter.
  const audio = await request<{ mime: string; data: string }>('POST', '/ai/tts', { text: text.slice(0, 6000) });
  playing = new Audio(`data:${audio.mime};base64,${audio.data}`);
  await playing.play();
  return playing;
}
