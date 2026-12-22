import { path } from './tree';
import type { Message } from './types';

const m = (id: string, parent: string | null, role: 'user' | 'assistant' = 'user'): Message => ({
  id,
  parent_id: parent,
  role,
  content: id,
  tools: [],
  created_at: '',
});

describe('path', () => {
  const tree = [m('q1', null), m('a1', 'q1', 'assistant'), m('a2', 'q1', 'assistant'), m('q2', 'a2'), m('q1b', null)];

  it('follows the newest branch at every fork', () => {
    expect(path(tree, {}).map((s) => s.message.id)).toEqual(['q1b']);
  });

  it('follows the chosen sibling, and says where it is among them', () => {
    const steps = path(tree, { '': 'q1' });
    expect(steps.map((s) => s.message.id)).toEqual(['q1', 'a2', 'q2']);
    expect(steps[1]).toMatchObject({ index: 1, count: 2 });
    expect(path(tree, { '': 'q1', q1: 'a1' }).map((s) => s.message.id)).toEqual(['q1', 'a1']);
  });

  it('is empty for an empty conversation', () => {
    expect(path([], {})).toEqual([]);
  });
});
