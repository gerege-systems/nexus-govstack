// The designer: a process is drawn and told what each of its elements does. It
// is saved as a draft whenever the person leaves it, and runs once published.
import { api, area, beforeLeaving, button, check, h, input, labelled, save, say, select } from './ui.js';
import { arrange, called, draw, height, isActivity, isDrawing, isEdge, isEvent, middle, repeats, shape, sizes, svg, title, way, width } from './diagram.js';

const palette = [
  [
    'Эхлэл, төгсгөл',
    [
      ['startEvent'],
      ['endEvent'],
      ['intermediateCatchEvent', { event: { kind: 'timer', after: 'PT1H' } }],
      ['intermediateThrowEvent', { event: { kind: 'message' } }],
    ],
  ],
  [
    'Алхам',
    [
      ['userTask', { task: {}, fields: [] }],
      ['serviceTask', { call: { connection: '', method: 'GET', path: '/' } }],
      ['scriptTask'],
      ['businessRuleTask'],
      ['sendTask', { event: { kind: 'message' } }],
      ['receiveTask', { event: { kind: 'message' } }],
      ['callActivity'],
      ['subProcess'],
      ['subProcess', { byEvent: true }],
      ['subProcess', { transaction: true }],
      ['task'],
    ],
  ],
  ['Салаа', [['exclusiveGateway'], ['parallelGateway'], ['inclusiveGateway'], ['eventBasedGateway']]],
  ['Зураглал', [['participant'], ['lane'], ['group'], ['textAnnotation'], ['dataObjectReference'], ['dataStoreReference']]],
];

const kinds = {
  startEvent: ['', 'timer', 'message', 'signal'],
  endEvent: ['', 'message', 'signal', 'error', 'escalation', 'compensate', 'cancel', 'terminate'],
  intermediateCatchEvent: ['timer', 'message', 'signal', 'conditional', 'link'],
  intermediateThrowEvent: ['', 'message', 'signal', 'escalation', 'compensate', 'link'],
  boundaryEvent: ['timer', 'message', 'signal', 'conditional', 'error', 'escalation', 'compensate', 'cancel'],
};
const kindNames = {
  '': 'Энгийн',
  timer: 'Цаг',
  message: 'Мессеж',
  signal: 'Дохио',
  conditional: 'Нөхцөл биелэх',
  error: 'Алдаа',
  escalation: 'Дээш мэдэгдэх',
  compensate: 'Хийснийг буцаах',
  cancel: 'Цуцлах',
  link: 'Холбоос (сумны оронд)',
  terminate: 'Бүгдийг зогсоох',
};
// Those that a boundary event, or the start of an event sub-process, can have
// without ending what goes on.
const gentle = ['timer', 'message', 'signal', 'conditional', 'escalation'];

const expression = 'JavaScript илэрхийлэл. Процессын утгыг нэрээр нь бичнэ.';

const canGrow = (n) => ['subProcess', 'participant', 'lane', 'group', 'textAnnotation'].includes(n.type);
const alone = (n) => n.byEvent || n.undoes; // no arrow leads to it, or out of it
const canLead = (n) => !isDrawing(n) && !alone(n) && n.type !== 'endEvent' && !(n.type === 'intermediateThrowEvent' && n.event?.kind === 'link');
const canFollow = (n) =>
  !isDrawing(n) && !alone(n) && n.type !== 'startEvent' && n.type !== 'boundaryEvent' && !(n.type === 'intermediateCatchEvent' && n.event?.kind === 'link');

export function blank(key, name) {
  return {
    key,
    name,
    isExecutable: true,
    nodes: [
      { id: 'start', type: 'startEvent', name: 'Эхлэл', x: 60, y: 122, w: 36, h: 36 },
      { id: 'userTask_1', type: 'userTask', name: 'Хянах', x: 170, y: 100, w: 110, h: 80, task: {}, fields: [] },
      { id: 'end', type: 'endEvent', name: 'Төгсгөл', x: 350, y: 122, w: 36, h: 36 },
    ],
    flows: [
      { id: 'flow_1', from: 'start', to: 'userTask_1' },
      { id: 'flow_2', from: 'userTask_1', to: 'end' },
    ],
  };
}

export async function designerView(view, p, go) {
  const [{ connections }, { processes }] = await Promise.all([api('/v1/connections'), api('/v1/processes')]);
  let model = arrange(p.draft);
  let faults = p.faults;
  let selected = '';
  let zoom = 1;
  let dirty = false;
  let past = [];
  let future = [];
  let linking = ''; // the element that an arrow is being drawn from

  const byID = (id) => model.nodes.find((n) => n.id === id);
  const flowByID = (id) => model.flows.find((f) => f.id === id);

  const canvas = h('div', { className: 'canvas', role: 'region', 'aria-label': 'Процессын зураг', tabIndex: -1 });
  const panel = h('aside', { className: 'panel', 'aria-label': 'Сонгосон зүйлийн тохиргоо' });
  const wrongs = h('div', { className: 'faults' });

  // paint draws everything again, and keeps the keyboard where it was.
  function paint(more = []) {
    const focused = canvas.contains(document.activeElement) ? document.activeElement.dataset.id : '';
    const bad = new Map(faults.map((f) => [f.element, f.message]));
    const n = byID(selected);
    const over = [...more];
    if (n && !linking) {
      if (canLead(n) || isDrawing(n))
        over.push(svg('circle', { class: 'handle', 'data-handle': 'link', cx: n.x + width(n) + 12, cy: middle(n)[1], r: 7 }, svg('title')));
      if (canGrow(n)) over.push(svg('rect', { class: 'handle', 'data-handle': 'size', x: n.x + width(n) - 5, y: n.y + height(n) - 5, width: 10, height: 10 }));
    }
    const { scrollLeft, scrollTop } = canvas;
    canvas.replaceChildren(
      draw(model, {
        zoom,
        over,
        look: (x) => ({
          class: [x.id === selected && 'selected', bad.has(x.id) && 'wrong'].filter(Boolean).join(' '),
          note: bad.get(x.id),
          badge: bad.has(x.id) ? '!' : '',
        }),
      }),
    );
    canvas.scrollTo(scrollLeft, scrollTop);
    for (const el of canvas.querySelectorAll('[data-id]')) {
      el.setAttribute('tabindex', '0');
      el.setAttribute('role', 'button');
      el.setAttribute('aria-label', el.dataset.says);
      el.setAttribute('aria-pressed', String(el.dataset.id === selected));
      if (el.dataset.id === focused) el.focus({ preventScroll: true });
    }
    undo.disabled = !past.length;
    redo.disabled = !future.length;
    keep.disabled = !dirty;
  }

  function remember() {
    past.push(JSON.stringify(model));
    if (past.length > 100) past.shift();
    future = [];
    dirty = true;
    look();
  }

  // look checks what was drawn, once the person pauses.
  let pause = 0;
  function look() {
    clearTimeout(pause);
    pause = setTimeout(async () => {
      if (!canvas.isConnected) return;
      const text = complete();
      const found = await api('/v1/check', 'POST', text).catch(() => null); // saving will say what is wrong
      if (!found || text !== complete()) return;
      faults = found.faults;
      paint();
      showFaults();
    }, 600);
  }
  function change(fn, rebuild = false) {
    remember();
    fn();
    paint();
    if (rebuild) properties();
  }
  function step(from, to) {
    if (!from.length) return;
    to.push(JSON.stringify(model));
    model = JSON.parse(from.pop());
    dirty = true;
    look();
    if (!byID(selected) && !flowByID(selected)) selected = '';
    paint();
    properties();
  }
  function choose(id) {
    if (linking && id && id !== linking && byID(id)) {
      const from = linking;
      linking = '';
      link(from, id);
      return;
    }
    linking = '';
    selected = id;
    paint();
    properties();
  }

  const freshID = (type) => {
    for (let i = 1; ; i++) if (!byID(`${type}_${i}`) && !flowByID(`${type}_${i}`)) return `${type}_${i}`;
  };

  // link draws an arrow, of the kind that fits what it connects.
  function link(from, to) {
    const [a, b] = [byID(from), byID(to)];
    if (!a || !b || a === b) return;
    let kind;
    const undoing = isEdge(a, 'compensate') && !isDrawing(b);
    if (undoing) {
      if (
        !isActivity(b) ||
        b.byEvent ||
        a.attachedTo === b.id ||
        model.flows.some((f) => (!f.kind && (f.from === to || f.to === to)) || (f.from === from && f.to !== to))
      )
        return say('Буцаах үйл явдлаас өөр сумгүй нэг л алхам руу холбоно.', true);
      if ((a.parent || '') !== (b.parent || '')) return say('Сум дэд процессын хилийг давдаггүй.', true);
      kind = 'association';
    } else if (a.type === 'participant' || b.type === 'participant') kind = 'message';
    else if (isDrawing(a) || isDrawing(b)) kind = 'association';
    else if (!canLead(a)) return say(a.type === 'endEvent' ? 'Төгсгөлөөс сум гарахгүй.' : `${title(a)}: эндээс сум гарахгүй.`, true);
    else if (!canFollow(b)) return say(isEvent(b) ? 'Эхлэл болон хил дээрх үйл явдал руу сум ордоггүй.' : `${title(b)}: энд сум ордоггүй.`, true);
    else if ((a.parent || '') !== (b.parent || '')) return say('Сум дэд процессын хилийг давдаггүй.', true);
    if (model.flows.some((f) => f.from === from && f.to === to)) return say('Ийм сум байна.', true);
    say('');
    const f = { id: freshID('flow'), from, to };
    if (kind) f.kind = kind;
    remember();
    model.flows.push(f);
    if (undoing) b.undoes = true;
    selected = f.id;
    paint();
    properties();
  }

  const inside = (n, x, y) => x > n.x && x < n.x + width(n) && y > n.y && y < n.y + height(n);
  const within = (id) => {
    const out = new Set([id]);
    for (let more = true; more; ) {
      more = false;
      for (const n of model.nodes)
        if (!out.has(n.id) && (out.has(n.parent) || out.has(n.attachedTo))) {
          out.add(n.id);
          more = true;
        }
    }
    return out;
  };
  // settle says which sub-process an element is in, by where it was put.
  function settle(n) {
    if (n.type === 'participant' || n.type === 'lane') return;
    if (n.type === 'boundaryEvent') {
      const host = byID(n.attachedTo);
      if (!host) return;
      n.parent = host.parent;
      // It sits on the nearest edge.
      const [x, y] = middle(n);
      const [l, r, t, b] = [host.x, host.x + width(host), host.y, host.y + height(host)];
      const [cx, cy] = [Math.min(Math.max(x, l), r), Math.min(Math.max(y, t), b)];
      const near = Math.min(cx - l, r - cx, cy - t, b - cy);
      const at = near === cx - l ? [l, cy] : near === r - cx ? [r, cy] : near === cy - t ? [cx, t] : [cx, b];
      n.x = Math.round(at[0] - width(n) / 2);
      n.y = Math.round(at[1] - height(n) / 2);
      return;
    }
    const own = within(n.id);
    const home = model.nodes
      .filter((s) => s.type === 'subProcess' && !own.has(s.id) && inside(s, ...middle(n)))
      .sort((a, b) => width(a) * height(a) - width(b) * height(b))[0];
    n.parent = home?.id;
  }

  function add(type, preset = {}) {
    remember();
    const [w, t] = sizes[type] || [110, 80];
    const n = { id: freshID(type), type, x: 0, y: 0, w, h: t, ...structuredClone(preset) };
    const from = byID(selected);
    const undoing = isEdge(from, 'compensate') && isActivity(n) && !n.byEvent && !model.flows.some((f) => f.from === from.id);
    const follows = from && canLead(from) && canFollow(n) && (undoing || !isEdge(from, 'compensate'));
    if (follows) {
      n.x = from.x + width(from) + (from.type.endsWith('Gateway') ? 110 : 60); // room for a condition
      n.y = Math.round(middle(from)[1] - t / 2);
      if (from.type === 'boundaryEvent') n.y = from.y + height(from) + 40;
    } else {
      n.x = Math.round((canvas.scrollLeft + 60) / zoom / 10) * 10;
      n.y = Math.round((canvas.scrollTop + 60) / zoom / 10) * 10;
    }
    if (!isDrawing(n) || type === 'textAnnotation') {
      const rooms = ['participant', 'lane', 'group', ...(type === 'subProcess' && !follows ? [] : ['subProcess'])];
      const free = () =>
        !model.nodes.some(
          (o) => !rooms.includes(o.type) && n.x < o.x + width(o) + 20 && o.x < n.x + w + 20 && n.y < o.y + height(o) + 20 && o.y < n.y + t + 20,
        );
      for (let i = 0; i < 50 && !free(); i++) n.y += 30;
    }
    model.nodes.push(n);
    settle(n);
    if (follows && (from.parent || '') === (n.parent || '')) {
      model.flows.push({ id: freshID('flow'), from: from.id, to: n.id, ...(undoing && { kind: 'association' }) });
      if (undoing) n.undoes = true;
    }
    if (n.byEvent) {
      const start = { id: freshID('startEvent'), type: 'startEvent', parent: n.id, x: n.x + 30, y: n.y + 80, w: 36, h: 36 };
      model.nodes.push({ ...start, event: { kind: 'message' } });
    }
    selected = n.id;
    paint();
    properties();
    canvas.querySelector(`[data-id="${CSS.escape(n.id)}"]`)?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }

  function attach(host) {
    remember();
    const n = {
      id: freshID('boundaryEvent'),
      type: 'boundaryEvent',
      attachedTo: host.id,
      parent: host.parent,
      w: 36,
      h: 36,
      event: { kind: 'timer', after: 'PT1H' },
    };
    const already = model.nodes.filter((o) => o.attachedTo === host.id).length;
    n.x = Math.round(host.x + width(host) - 30 - already * 42);
    n.y = Math.round(host.y + height(host) - 18);
    model.nodes.push(n);
    selected = n.id;
    paint();
    properties();
  }

  // tidy lets go of what undid a step and is no longer connected with it.
  function tidy() {
    for (const n of model.nodes)
      if (
        n.undoes &&
        !model.flows.some((f) => f.kind === 'association' && [f.from, f.to].includes(n.id) && [f.from, f.to].some((id) => isEdge(byID(id), 'compensate')))
      )
        delete n.undoes;
  }

  function remove() {
    const n = byID(selected);
    change(() => {
      if (n) {
        const gone = within(n.id);
        model.nodes = model.nodes.filter((x) => !gone.has(x.id));
        model.flows = model.flows.filter((f) => !gone.has(f.from) && !gone.has(f.to));
      } else model.flows = model.flows.filter((f) => f.id !== selected);
      for (const x of model.nodes) if (x.default && !flowByID(x.default)) delete x.default;
      tidy();
      selected = '';
    }, true);
    canvas.focus();
  }

  // moved is what goes along with an element.
  function moved(n) {
    const out = within(n.id);
    if (n.type === 'participant') for (const o of model.nodes) if (inside(n, ...middle(o))) for (const id of within(o.id)) out.add(id);
    return out;
  }
  function shift(ids, was, dx, dy) {
    for (const n of model.nodes)
      if (ids.has(n.id)) {
        n.x = Math.round(was.get(n.id)[0] + dx);
        n.y = Math.round(was.get(n.id)[1] + dy);
      }
    for (const f of model.flows) if (ids.has(f.from) || ids.has(f.to)) delete f.points;
  }

  canvas.addEventListener('pointerdown', (e) => {
    if (e.button) return;
    const handle = e.target.dataset?.handle;
    const id = e.target.closest?.('[data-id]')?.dataset.id || '';
    if (!handle) {
      if (id !== selected || linking) choose(id);
      if (!byID(id)) return;
    }
    const n = byID(selected);
    if (!n) return;
    e.preventDefault();
    canvas.setPointerCapture(e.pointerId);
    canvas.querySelector(`[data-id="${CSS.escape(n.id)}"]`)?.focus({ preventScroll: true });
    const from = [e.clientX, e.clientY];
    const ids = moved(n);
    const was = new Map(model.nodes.map((x) => [x.id, [x.x, x.y]]));
    const size = [width(n), height(n)];
    let going = false;
    const move = (m) => {
      let [dx, dy] = [(m.clientX - from[0]) / zoom, (m.clientY - from[1]) / zoom];
      if (!going && Math.hypot(dx, dy) < 4) return;
      if (!going && handle !== 'link') remember();
      going = true;
      if (handle === 'link') {
        const [x, y] = [n.x + width(n) + 12, middle(n)[1]];
        paint([svg('path', { class: 'drawing', d: `M${x} ${y}L${x + dx} ${y + dy}` })]);
        return;
      }
      [dx, dy] = [Math.round(dx / 10) * 10, Math.round(dy / 10) * 10];
      if (handle === 'size') {
        n.w = Math.max(60, size[0] + dx);
        n.h = Math.max(30, size[1] + dy);
        for (const f of model.flows) if (f.from === n.id || f.to === n.id) delete f.points;
      } else shift(ids, was, dx, dy);
      paint();
    };
    const end = (m) => {
      canvas.removeEventListener('pointermove', move);
      canvas.removeEventListener('pointerup', end);
      canvas.removeEventListener('pointercancel', end);
      if (!going) return;
      if (handle === 'link') {
        paint();
        const to = document.elementsFromPoint(m.clientX, m.clientY).map((el) => el.closest?.('.node')?.dataset.id);
        const target = to.find((x) => x && x !== n.id);
        if (target) link(n.id, target);
        return;
      }
      if (!handle) settle(n);
      paint();
    };
    canvas.addEventListener('pointermove', move);
    canvas.addEventListener('pointerup', end);
    canvas.addEventListener('pointercancel', end);
  });

  canvas.addEventListener('keydown', (e) => {
    const id = document.activeElement?.dataset?.id;
    if ((e.ctrlKey || e.metaKey) && ['z', 'y'].includes(e.key.toLowerCase())) {
      e.preventDefault();
      if (e.key.toLowerCase() === 'y' || e.shiftKey) step(future, past);
      else step(past, future);
      return;
    }
    if (e.key === 'Escape') choose('');
    if (!id) return;
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      choose(id);
      return;
    }
    if (id !== selected) return;
    if (e.key === 'Delete' || e.key === 'Backspace') {
      e.preventDefault();
      remove();
      return;
    }
    const by = { ArrowLeft: [-10, 0], ArrowRight: [10, 0], ArrowUp: [0, -10], ArrowDown: [0, 10] }[e.key];
    const n = byID(id);
    if (!by || !n) return;
    e.preventDefault();
    change(() => {
      const ids = moved(n);
      shift(ids, new Map(model.nodes.map((x) => [x.id, [x.x, x.y]])), ...by);
      settle(n);
    });
  });

  // Below is what is told about the element that is selected.

  const text = (label, of, name, hint, more = {}) => {
    const c = input(of[name], more);
    c.addEventListener('change', () => change(() => (of[name] = c.value.trim() || undefined)));
    return labelled(label, c, hint);
  };
  const long = (label, of, name, hint, rows = 4) => {
    const c = area(of[name] || '', { rows });
    c.addEventListener('change', () => change(() => (of[name] = c.value.trim() ? c.value : undefined)));
    return labelled(label, c, hint);
  };
  const tick = (label, of, name, hint) => {
    const c = check(of[name]);
    c.addEventListener('change', () => change(() => (of[name] = c.checked || undefined)));
    return labelled(label, c, hint);
  };
  const pick = (label, of, name, options, hint, rebuild = false) => {
    const known = options.some(([v]) => v === (of[name] || ''));
    const c = select(known ? options : [[of[name], `${of[name]} (алга)`], ...options], of[name] || '');
    c.addEventListener('change', () => change(() => (of[name] = c.value || undefined), rebuild));
    return labelled(label, c, hint);
  };
  const whole = (label, of, name, hint) => {
    const c = h('input', { type: 'number', min: 0, value: of[name] || '' });
    c.addEventListener('change', () => change(() => (of[name] = Number.parseInt(c.value, 10) || undefined)));
    return labelled(label, c, hint);
  };

  // several is a list of small rows: [name, label, control maker].
  function several(legend, of, name, columns, hint) {
    const body = h('div', {});
    const read = () => {
      const all = [...body.children].map((row) => row.value());
      change(() => (of[name] = all.length ? all : undefined));
    };
    const row = (value) => {
      const controls = columns.map(([key, label, make]) => {
        const c = make(value[key]);
        c.el.setAttribute('aria-label', label);
        c.el.placeholder = label;
        c.el.title = label;
        c.el.addEventListener('change', read);
        return [key, c];
      });
      const r = h(
        'div',
        { className: 'piece' },
        controls.map(([, c]) => c.el),
        button('Хасах', () => {
          r.remove();
          read();
        }),
      );
      r.value = () => Object.fromEntries(controls.map(([key, c]) => [key, c.value()]).filter(([, v]) => v !== undefined));
      return r;
    };
    body.append(...(of[name] || []).map(row));
    return h(
      'fieldset',
      { className: 'pieces' },
      h('legend', {}, legend),
      hint && h('p', { className: 'hint' }, hint),
      body,
      button('Нэмэх', () => {
        body.append(row({}));
        body.lastChild.querySelector('input').focus();
      }),
    );
  }
  const plain = (always) => (v) => {
    const el = input(v || '');
    return { el, value: () => el.value.trim() || (always ? '' : undefined) };
  };
  const values = (legend, of, name, hint) =>
    several(
      legend,
      of,
      name,
      [
        ['name', 'Нэр', plain(true)],
        ['value', 'Илэрхийлэл', plain(true)],
      ],
      hint,
    );
  const fields = (n, legend, hint) =>
    several(
      legend,
      n,
      'fields',
      [
        ['name', 'Нэр (латин)', plain(true)],
        ['title', 'Асуулт', plain(false)],
        [
          'type',
          'Төрөл',
          (v) => {
            const el = select([['text', 'текст'], ['number', 'тоо'], ['yes-no', 'тийм/үгүй'], ['date', 'огноо'], ['choice', 'сонголт']], v || 'text'); // prettier-ignore
            return { el, value: () => el.value };
          },
        ],
        [
          'options',
          'Сонголтууд, | тэмдгээр',
          (v) => {
            const el = input((v || []).join(' | '));
            const all = () => el.value.split('|').map((x) => x.trim()).filter(Boolean); // prettier-ignore
            return { el, value: () => (all().length ? all() : undefined) };
          },
        ],
        [
          'required',
          'Заавал',
          (v) => {
            const el = check(v);
            return { el, value: () => el.checked || undefined };
          },
        ],
      ],
      hint,
    );

  const other = processes.filter((x) => x.key !== model.key).map((x) => [x.key, x.name]);
  const systems = connections.map((c) => [c.name, c.description || c.name]);

  // starts is whether an event starts its sub-process.
  const starts = (n) => n.type === 'startEvent' && byID(n.parent)?.byEvent;
  function possible(n) {
    if (starts(n)) return [...gentle, 'error'];
    const host = byID(n.type === 'boundaryEvent' ? n.attachedTo : n.parent);
    return kinds[n.type]?.filter(
      (k) =>
        k === (n.event?.kind || '') ||
        ((k !== 'cancel' || host?.transaction) && (k !== 'escalation' || n.type !== 'boundaryEvent' || host?.type === 'subProcess')),
    );
  }
  // undoable are the steps that a compensation event could undo from where it is.
  function undoable(n) {
    const out = [];
    for (let parent = n.parent || ''; ; parent = byID(parent).parent || '') {
      for (const x of model.nodes)
        if ((x.parent || '') === parent && !x.byEvent && (x.type === 'subProcess' || model.nodes.some((b) => b.attachedTo === x.id && isEdge(b, 'compensate'))))
          out.push(x);
      if (!byID(parent)?.byEvent) return out;
    }
  }

  function event(n) {
    const options = possible(n);
    const e = n.event || {};
    const c = options && select(options.map((k) => [k, kindNames[k]]), e.kind || ''); // prettier-ignore
    c?.addEventListener('change', () =>
      change(() => {
        const was = e.kind;
        n.event = c.value ? { kind: c.value, name: ['message', 'signal'].includes(c.value) ? e.name : undefined } : undefined;
        if (!gentle.includes(c.value)) delete n.keepsRunning;
        // What undoes a step is not led to by an arrow, and the other way round.
        if (n.type === 'boundaryEvent' && (was === 'compensate') !== (c.value === 'compensate')) model.flows = model.flows.filter((f) => f.from !== n.id);
        if (c.value === 'link') model.flows = model.flows.filter((f) => (n.type === 'intermediateThrowEvent' ? f.from : f.to) !== n.id);
        tidy();
      }, true),
    );
    const waits = ['startEvent', 'intermediateCatchEvent', 'receiveTask', 'boundaryEvent'].includes(n.type);
    const out = [c && labelled('Төрөл', c)];
    if (e.kind === 'message') out.push(text('Мессежийн нэр', e, 'name'));
    if (e.kind === 'message' && (n.type !== 'startEvent' || starts(n)))
      out.push(
        text(
          'Түлхүүр',
          e,
          'key',
          waits ? 'Аль мессежийг хүлээхийг ялгах илэрхийлэл, жишээ нь: caseNumber' : 'Хүлээж авагч нь ижил түлхүүртэй байна, жишээ нь: caseNumber',
        ),
      );
    if (e.kind === 'signal') out.push(text('Дохионы нэр', e, 'name', 'Хүлээж байгаа бүх процесст хүрнэ.'));
    if (e.kind === 'conditional')
      out.push(
        text('Нөхцөл', e, 'when', 'Утга өөрчлөгдөх бүрд шалгана. Жишээ нь: paid && documents.length > 2. Утга байхгүй байж болох бол vars.paid гэж бичнэ.'),
      );
    if (e.kind === 'link') out.push(text('Холбоосын нэр', e, 'name', 'Ижил нэртэй холбоос илгээсэн газраас хүлээж буй газар руу шууд үргэлжилнэ.'));
    if (e.kind === 'escalation')
      out.push(
        text('Мэдэгдлийн код', e, 'name', waits ? 'Хоосон бол ямар ч мэдэгдлийг барина.' : 'Гадна талын дэд процессын хил дээр барина. Ажил үргэлжилнэ.'),
      );
    if (e.kind === 'compensate' && n.type !== 'boundaryEvent')
      out.push(
        pick('Юуг буцаах', e, 'name', [['', 'Хийсэн бүгдийг'], ...undoable(n).map((x) => [x.id, title(x)])], 'Сүүлд хийснээс нь эхэлж буцаана. Дуусахыг нь хүлээнэ.'), // prettier-ignore
      );
    if (isEdge(n, 'compensate')) out.push(h('p', { className: 'hint' }, 'Энэ алхмыг буцаах ажил руу сум зурна. Тэр нь зөвхөн буцаах үед хийгдэнэ.'));
    if (e.kind === 'cancel') out.push(h('p', { className: 'hint' }, 'Дэд процесс дотор хийснийг бүгдийг буцаагаад, хил дээрх Цуцлах үйл явдлаас үргэлжилнэ.'));
    if (e.kind === 'error')
      out.push(text('Алдааны код', e, 'name', n.type === 'boundaryEvent' ? 'Хоосон бол ямар ч алдааг барина. Жишээ нь: HTTP_404, CALL_FAILED' : ''));
    if (e.kind === 'timer') {
      if (n.type !== 'startEvent' || starts(n)) out.push(text('Хэр удаан', e, 'after', 'PT15M = 15 минут, P3D = 3 хоног. = тэмдгээр эхэлбэл илэрхийлэл.'));
      out.push(text('Эсвэл хэзээ', e, 'at', '2026-12-31T09:00'));
      if ((n.type === 'startEvent' && !starts(n)) || n.keepsRunning)
        out.push(text('Эсвэл давтамж', e, 'every', '0 9 * * 1-5 = ажлын өдөр 9 цагт, R3/PT1H = цаг тутам 3 удаа.'));
    }
    return out;
  }

  function about(n) {
    const out = [text('Нэр', n, 'name')];
    if (isDrawing(n)) return n.type === 'textAnnotation' ? [long('Тайлбар', n, 'name')] : out;
    if ((n.type === 'boundaryEvent' || starts(n)) && gentle.includes(n.event?.kind)) {
      const c = check(n.keepsRunning);
      c.addEventListener('change', () => change(() => (n.keepsRunning = c.checked || undefined), true));
      out.push(labelled(starts(n) ? 'Бусад ажлыг зогсоохгүй, зэрэг явуулна' : 'Алхмыг зогсоохгүй, зэрэг явуулна', c));
    }
    if (isEvent(n) || n.type === 'sendTask' || n.type === 'receiveTask') out.push(event(n));
    if (n.type === 'startEvent' && !n.parent) out.push(fields(n, 'Эхлүүлэхэд хэрэгтэй утга', 'Эдгээрийг өгөөгүй бол процесс эхлэхгүй.'));
    if (n.type === 'userTask') {
      n.task ||= {};
      const groups = input((n.task.groups || []).join(', '));
      groups.addEventListener('change', () => {
        const all = groups.value.split(',').map((x) => x.trim()).filter(Boolean); // prettier-ignore
        change(() => (n.task.groups = all.length ? all : undefined));
      });
      out.push(
        labelled('Аль бүлэгт', groups, 'Таслалаар. Бүлгийг Хүмүүс хэсэгт нэмнэ. Хоосон бол хэн ч хийнэ.'),
        text('Эсвэл нэг хүнд', n.task, 'assignee', 'Хэрэглэгчийн нэр, эсвэл = тэмдгээр эхэлсэн илэрхийлэл.'),
        text('Хугацаа', n.task, 'due', 'P3D = 3 хоногийн дотор'),
        fields(n, 'Асуух зүйл', 'Хариулт нь ижил нэртэй утга болно.'),
        values('Харуулах утга', n, 'inputs', expression),
      );
    }
    if (n.type === 'serviceTask') {
      n.call ||= { connection: '', method: 'GET', path: '/' };
      out.push(
        pick('Холболт', n.call, 'connection', [['', 'Сонгоно уу'], ...systems], systems.length ? '' : 'Эхлээд Холболт хэсэгт системээ нэмнэ үү.'),
        pick('Арга', n.call, 'method', ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map((m) => [m, m])), // prettier-ignore
        text('Зам', n.call, 'path', '/v1/cases эсвэл =`/v1/cases/${id}`'),
        long('Илгээх бие', n.call, 'body', 'Жишээ нь: ({ name: applicant })'),
        values('Толгой', n.call, 'headers', expression),
        whole('Дахин оролдох тоо', n.call, 'retries', 'Систем хариу өгөхгүй бол 10 секундээс эхлэн завсарлаж дахин дуудна.'),
        whole('Хариу хүлээх секунд', n.call, 'timeout'),
        values('Авч үлдэх утга', n, 'outputs', 'Хариу нь response.body, төлөв нь response.status.'),
      );
    }
    if (n.type === 'scriptTask') out.push(long('Скрипт', n, 'script', 'JavaScript. Утгыг vars-аас уншиж, vars руу бичнэ: vars.total = price * 2', 8));
    if (n.type === 'businessRuleTask') out.push(rules(n));
    if (n.type === 'callActivity')
      out.push(
        pick('Процесс', n, 'calls', [['', 'Сонгоно уу'], ...other]),
        values('Өгөх утга', n, 'inputs', expression),
        values('Авах утга', n, 'outputs', 'Тэр процессын утга нь result дотор байна.'),
      );
    if (n.type === 'subProcess')
      out.push(values('Өөрийн утга', n, 'inputs', 'Зөвхөн дэд процесс дотор харагдана.'), values('Гаргах утга', n, 'outputs', expression));
    const sends =
      n.type === 'sendTask' || (['intermediateThrowEvent', 'endEvent'].includes(n.type) && ['message', 'signal', 'escalation'].includes(n.event?.kind));
    if (sends) out.push(values('Илгээх утга', n, 'inputs', expression));
    if (sends && n.event.kind === 'message') {
      const c = select([['', 'Энд ажилладаг процесс руу'], ...systems], n.send?.connection || '');
      c.addEventListener('change', () => change(() => (n.send = c.value ? { connection: c.value, path: n.send?.path || '/' } : undefined), true));
      out.push(labelled('Хаашаа', c), n.send && text('Зам', n.send, 'path'));
    }
    if (
      ['receiveTask', 'intermediateCatchEvent', 'boundaryEvent', 'startEvent'].includes(n.type) &&
      ['message', 'signal', 'error', 'escalation'].includes(n.event?.kind)
    )
      out.push(
        values(
          'Авч үлдэх утга',
          n,
          'outputs',
          n.event.kind === 'error'
            ? 'Алдаа нь error.code, error.message.'
            : n.event.kind === 'escalation'
              ? 'Код нь escalation.code, утга нь message дотор.'
              : 'Ирсэн утга нь message дотор. Хоосон бол бүгдийг авна.',
        ),
      );
    if (isActivity(n) && !n.byEvent) out.push(loop(n));
    return out;
  }

  // rules is a decision table: a row is a condition, and values a line each.
  const rules = (n) =>
    several(
      'Дүрэм',
      n,
      'rules',
      [
        ['when', 'Нөхцөл', plain(false)],
        [
          'set',
          'Утга, мөр бүрд: нэр = илэрхийлэл',
          (v) => {
            const el = area((v || []).map((x) => `${x.name} = ${x.value}`).join('\n'), { rows: 2 });
            const all = () =>
              el.value
                .split('\n')
                .filter((l) => l.trim())
                .map((l) => {
                  const at = l.indexOf('=');
                  return at < 0 ? { name: l.trim(), value: '' } : { name: l.slice(0, at).trim(), value: l.slice(at + 1).trim() };
                });
            return { el, value: () => (all().length ? all() : undefined) };
          },
        ],
      ],
      'Дээрээс нь шалгаж, биелсэн эхний дүрмийн утгыг авна. Нөхцөлгүй дүрэм үргэлж биелнэ, тул сүүлд нь тавина. Аль нь ч биелэхгүй бол NO_RULE алдаа гарна.',
    );

  function loop(n) {
    const how = select([['', 'Нэг л удаа'], ['over', 'Жагсаалтын зүйл бүрд'], ['while', 'Нөхцөл биелж байх хооронд']], n.loop ? (repeats(n.loop) ? 'while' : 'over') : ''); // prettier-ignore
    how.addEventListener('change', () => change(() => (n.loop = { over: { over: '' }, while: { over: '', while: '' } }[how.value]), true));
    if (repeats(n.loop)) {
      const l = n.loop;
      const as = input(l.while);
      as.addEventListener('change', () => change(() => (l.while = as.value.trim())));
      return h(
        'details',
        { open: true },
        h('summary', {}, 'Давталт'),
        labelled('Хэдэн удаа хийх', how),
        labelled('Ямар үед дахих', as, 'Давталт бүрийн дараа шалгана. Жишээ нь: !complete'),
        tick('Эхний удаагаас өмнө ч шалгах', l, 'first', 'Биелэхгүй бол нэг ч удаа хийхгүй.'),
        whole('Хамгийн олон удаа', l, 'most'),
        text('Цуглуулах утга', l, 'collect', expression),
        text('Цуглуулсны нэр', l, 'into'),
      );
    }
    return h(
      'details',
      { open: !!n.loop },
      h('summary', {}, 'Давталт'),
      labelled('Хэдэн удаа хийх', how),
      n.loop && [
        text('Юугаар', n.loop, 'over', 'Жагсаалт эсвэл тоо өгөх илэрхийлэл, жишээ нь: documents'),
        text('Зүйлийн нэр', n.loop, 'item', 'Давталт бүрд энэ нэртэй утга болно.'),
        tick('Нэг нэгээр нь дараалуулах', n.loop, 'sequential'),
        text('Цуглуулах утга', n.loop, 'collect', expression),
        text('Цуглуулсны нэр', n.loop, 'into'),
        text('Эрт зогсоох нөхцөл', n.loop, 'until', expression),
      ],
    );
  }

  function properties() {
    const n = byID(selected);
    const f = flowByID(selected);
    if (linking) {
      panel.replaceChildren(
        h('h3', {}, 'Сум зурах'),
        h('p', {}, 'Сум хүрэх зүйлийг зураг дээр сонгоно уу.'),
        button('Болих', () => choose(linking)),
      );
      return;
    }
    if (n) {
      const quick = isEdge(n, 'compensate')
        ? [['serviceTask', { call: { connection: '', method: 'POST', path: '/' } }], ['userTask', { task: {}, fields: [] }], ['scriptTask']] // prettier-ignore
        : canLead(n) && !(n.type === 'eventBasedGateway')
          ? [['userTask', { task: {}, fields: [] }], ['serviceTask', { call: { connection: '', method: 'GET', path: '/' } }], ['exclusiveGateway'], ['endEvent']] // prettier-ignore
          : n.type === 'eventBasedGateway'
            ? [
                ['intermediateCatchEvent', { event: { kind: 'timer', after: 'PT1H' } }],
                ['receiveTask', { event: { kind: 'message' } }],
              ]
            : [];
      panel.replaceChildren(
        ...h(
          'div',
          {},
          h('h3', {}, called(n), ' ', h('small', {}, n.id)),
          h(
            'div',
            { className: 'row' },
            button('Сум зурах', () => {
              linking = n.id;
              paint();
              properties();
            }),
            isActivity(n) && !n.byEvent && button('Хил дээр үйл явдал нэмэх', () => attach(n)),
            button('Устгах', remove, 'quiet danger'),
          ),
          quick.length > 0 && h('div', { className: 'row' }, isEdge(n, 'compensate') ? 'Буцаах ажил:' : 'Дараа нь:', quick.map(([type, preset]) => button(called({ type }), () => add(type, preset)))), // prettier-ignore
          about(n),
        ).childNodes,
      );
      return;
    }
    if (f) {
      const from = byID(f.from);
      const usual = check(from?.default === f.id);
      usual.addEventListener('change', () => change(() => (from.default = usual.checked ? f.id : undefined), true));
      const chooses = !f.kind && from && (from.type === 'exclusiveGateway' || from.type === 'inclusiveGateway' || isActivity(from));
      panel.replaceChildren(
        ...h(
          'div',
          {},
          h('h3', {}, 'Сум ', h('small', {}, f.id)),
          h('div', { className: 'row' }, button('Устгах', remove, 'quiet danger')),
          text('Нэр', f, 'name'),
          chooses && from.default !== f.id && text('Нөхцөл', f, 'condition', 'Жишээ нь: amount > 1000 && approved'),
          chooses && labelled('Өөр нөхцөл биелээгүй үед энэ замаар явна', usual),
        ).childNodes,
      );
      return;
    }
    panel.replaceChildren(
      ...h(
        'div',
        {},
        h('h3', {}, 'Процесс ', h('small', {}, model.key)),
        text('Нэр', model, 'name'),
        long('Тайлбар', model, 'description'),
        pick('Төрөл', model, 'type', [['', 'Заагаагүй'], ['Public', 'Нийтийн'], ['Private', 'Дотоод']]), // prettier-ignore
        tick('Ажиллуулах боломжтой', model, 'isExecutable', 'Зөвхөн зураг бол тэмдэглэхгүй.'),
        h('p', { className: 'hint' }, 'Зураг дээр дарж сонгоно. Чирж зөөнө. Баруун талын цэгээс чирж сум зурна.'),
      ).childNodes,
    );
  }

  function showFaults() {
    wrongs.replaceChildren(
      ...(faults.length
        ? [
            h('h3', {}, 'Нийтлэхээс өмнө засах зүйл'),
            h(
              'ul',
              {},
              faults.map((f) => h('li', {}, f.element ? button(f.message, () => choose(f.element), 'link') : f.message)),
            ),
          ]
        : []),
    );
  }

  // complete gives every arrow its points, which other tools draw it by.
  function complete() {
    const all = new Map(model.nodes.map((n) => [n.id, n]));
    return JSON.stringify({ ...model, flows: model.flows.map((f) => ({ ...f, points: way(f, all) || undefined })) });
  }
  async function store() {
    if (!dirty) return;
    const sent = await api(`/v1/processes/${encodeURIComponent(p.key)}/draft`, 'PUT', complete());
    dirty = false;
    faults = sent.faults;
    paint();
    showFaults();
  }
  beforeLeaving(store);

  const undo = button('Буцаах', () => step(past, future));
  const redo = button('Дахих', () => step(future, past));
  const keep = button('Хадгалах', async () => {
    await store();
    say('Хадгаллаа.');
  });
  const file = h('input', {
    type: 'file',
    accept: '.bpmn,.xml',
    hidden: true,
    onchange: async () => {
      const [f] = file.files;
      if (!f) return;
      const { model: read } = await api('/v1/check', 'POST', await f.text(), { 'Content-Type': 'application/xml' });
      file.value = '';
      remember();
      model = arrange({ ...read, key: p.key });
      selected = '';
      await store();
      properties();
      say('Файлыг уншлаа. Буцаах товчоор өмнөхөө сэргээж болно.');
    },
  });

  const mini = (type, preset) => {
    const n = { type, x: 0, y: 0, ...preset };
    const [w, t] = [width(n), height(n)];
    const room = ['participant', 'lane', 'group', 'subProcess', 'textAnnotation'].includes(type);
    const small = room ? { ...n, w: 60, h: 44, name: ' ' } : isActivity(n) ? { ...n, w: 26, h: 26 } : n;
    const parts = shape(small);
    return svg(
      'svg',
      { class: 'diagram mini', viewBox: room ? '-2 -2 64 48' : isActivity(n) ? '-1 -1 28 28' : `-2 -2 ${w + 4} ${t + 4}`, 'aria-hidden': 'true' },
      parts.filter((el) => el && el.tagName !== 'text'),
    );
  };

  view.replaceChildren(
    h(
      'div',
      { className: 'row' },
      keep,
      button('Нийтлэх', async () => {
        await store();
        const v = await api(`/v1/processes/${encodeURIComponent(p.key)}/publish`, 'POST');
        await go.open();
        say(`${v.version}-р хувилбарыг нийтэллээ. Шинээр эхлэх процесс үүгээр явна.`);
      }, 'main'), // prettier-ignore
      undo,
      redo,
      button('Томруулах', () => ((zoom = Math.min(2, zoom * 1.25)), paint())),
      button('Жижигрүүлэх', () => ((zoom = Math.max(0.25, zoom / 1.25)), paint())),
      button('BPMN файлаас', () => file.click()),
      button('BPMN татах', async () => {
        await store();
        await save(`/v1/processes/${encodeURIComponent(p.key)}/bpmn`, `${p.key}.bpmn`);
      }),
      file,
    ),
    h(
      'div',
      { className: 'designer' },
      h(
        'div',
        { className: 'palette', role: 'group', 'aria-label': 'Нэмэх зүйлс' },
        palette.map(([legend, all]) =>
          h(
            'div',
            {},
            h('h4', {}, legend),
            all.map(([type, preset]) =>
              h('button', { type: 'button', className: 'quiet', onclick: () => add(type, preset) }, mini(type, preset), called({ type, ...preset })),
            ),
          ),
        ),
      ),
      canvas,
      panel,
    ),
    wrongs,
    p.version === 0 && !faults.length ? h('p', { className: 'hint' }, 'Нийтэлсний дараа ажиллуулж болно.') : '',
  );
  paint();
  properties();
  showFaults();
}
