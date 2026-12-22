import type { Message } from './types';

/** children groups a conversation's messages under their parent, oldest first ('' is the root). */
function children(messages: Message[]): Map<string, Message[]> {
  const out = new Map<string, Message[]>();
  for (const m of messages) {
    const key = m.parent_id ?? '';
    const list = out.get(key);
    if (list) list.push(m);
    else out.set(key, [m]);
  }
  return out;
}

export type Step = { message: Message; index: number; count: number };

/**
 * path is the branch shown: from the root, at each fork the sibling chosen in
 * `chosen` (by parent), else the newest — which is where a new message lands.
 */
export function path(messages: Message[], chosen: Record<string, string>): Step[] {
  const tree = children(messages);
  const out: Step[] = [];
  let parent = '';
  for (;;) {
    const siblings = tree.get(parent);
    if (!siblings || siblings.length === 0) return out;
    const pick = chosen[parent];
    let index = siblings.findIndex((m) => m.id === pick);
    if (index < 0) index = siblings.length - 1;
    const message = siblings[index];
    out.push({ message, index, count: siblings.length });
    parent = message.id;
  }
}
