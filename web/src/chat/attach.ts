/** What a question may carry; the server checks the same (internal/domain/chat/files.go). */
export const MAX_FILES = 4;
const MAX_IMAGE = 5 << 20;
const MAX_DOCUMENT = 256 << 10;
export const ACCEPT = 'image/png,image/jpeg,image/webp,image/gif,.txt,.md,.csv,.json,text/plain,text/markdown,text/csv,application/json';

/** Upload is a file as a question carries it: data is base64. */
export type Upload = { name: string; mime: string; data: string; size: number };

export const isImage = (mime: string) => mime.startsWith('image/');

/** check names why a file cannot be attached, or null. */
export function check(file: File): 'tooLarge' | 'unsupported' | null {
  const image = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'].includes(file.type);
  const document = /\.(txt|md|csv|json)$/i.test(file.name) || ['text/plain', 'text/markdown', 'text/csv', 'application/json'].includes(file.type);
  if (!image && !document) return 'unsupported';
  if (file.size > (image ? MAX_IMAGE : MAX_DOCUMENT)) return 'tooLarge';
  return null;
}

/** read turns a picked file into an upload. */
export async function read(file: File): Promise<Upload> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = '';
  for (let i = 0; i < bytes.length; i += 0x8000) binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return { name: file.name, mime: file.type, data: btoa(binary), size: file.size };
}
