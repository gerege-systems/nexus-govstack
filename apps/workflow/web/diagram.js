// A process as a picture: the model that the block keeps, drawn as SVG. The
// designer and the view of a running instance use the same one.

export const names = {
  startEvent: 'Эхлэл',
  endEvent: 'Төгсгөл',
  intermediateCatchEvent: 'Хүлээх',
  intermediateThrowEvent: 'Илгээх үйл явдал',
  boundaryEvent: 'Хил дээрх үйл явдал',
  task: 'Алхам',
  manualTask: 'Гар ажил',
  userTask: 'Хүний даалгавар',
  serviceTask: 'Систем дуудах',
  scriptTask: 'Скрипт',
  businessRuleTask: 'Дүрмээр шийдэх',
  sendTask: 'Мессеж илгээх',
  receiveTask: 'Мессеж хүлээх',
  callActivity: 'Өөр процесс дуудах',
  subProcess: 'Дэд процесс',
  eventSubProcess: 'Үйл явдлаар эхлэх дэд процесс',
  transaction: 'Буцаагдаж болох дэд процесс',
  exclusiveGateway: 'Аль нэг зам',
  inclusiveGateway: 'Хэд хэдэн зам',
  parallelGateway: 'Зэрэг',
  eventBasedGateway: 'Аль түрүүлсэн үйл явдал',
  participant: 'Оролцогч',
  lane: 'Эгнээ',
  textAnnotation: 'Тайлбар',
  dataObjectReference: 'Баримт',
  dataStoreReference: 'Өгөгдлийн сан',
  group: 'Бүлэглэл',
};

export const sizes = {
  startEvent: [36, 36],
  endEvent: [36, 36],
  intermediateCatchEvent: [36, 36],
  intermediateThrowEvent: [36, 36],
  boundaryEvent: [36, 36],
  exclusiveGateway: [50, 50],
  inclusiveGateway: [50, 50],
  parallelGateway: [50, 50],
  eventBasedGateway: [50, 50],
  subProcess: [360, 200],
  participant: [700, 260],
  lane: [670, 130],
  textAnnotation: [140, 50],
  dataObjectReference: [36, 50],
  dataStoreReference: [50, 50],
  group: [220, 160],
};

export const isEvent = (n) => n.type.endsWith('Event');
export const isGateway = (n) => n.type.endsWith('Gateway');
export const isDrawing = (n) => ['participant', 'lane', 'textAnnotation', 'dataObjectReference', 'dataStoreReference', 'group'].includes(n.type);
export const isActivity = (n) => !isEvent(n) && !isGateway(n) && !isDrawing(n);
export const width = (n) => n.w || (sizes[n.type] || [110, 80])[0];
export const height = (n) => n.h || (sizes[n.type] || [110, 80])[1];
export const middle = (n) => [n.x + width(n) / 2, n.y + height(n) / 2];
// called is the name of what an element is.
export const called = (n) => names[n.byEvent ? 'eventSubProcess' : n.transaction ? 'transaction' : n.type] || n.type;
export const title = (n) => n.name || called(n) || n.id;
export const isEdge = (n, kind) => n?.type === 'boundaryEvent' && n.event?.kind === kind;

// arrange gives a model that came without a picture one: column by column, by how
// far an element is from the start.
export function arrange(model) {
  if (model.nodes.every((n) => n.w || isDrawing(n))) return model;
  model.nodes = model.nodes.filter((n) => n.w || !['lane', 'group'].includes(n.type));
  for (const f of model.flows) delete f.points;
  // What undoes a step, and where a link is caught, come after what leads there
  // without an arrow.
  const byID = new Map(model.nodes.map((n) => [n.id, n]));
  const leads = model.flows.filter((f) => !f.kind || (isEdge(byID.get(f.from), 'compensate') && byID.get(f.to)?.undoes));
  const links = model.nodes.filter((n) => n.event?.kind === 'link');
  for (const a of links.filter((n) => n.type === 'intermediateThrowEvent'))
    for (const b of links)
      if (b.type === 'intermediateCatchEvent' && b.event.name === a.event.name && (a.parent || '') === (b.parent || '')) leads.push({ from: a.id, to: b.id });
  const place = (parent, left, top) => {
    const beside = model.nodes.filter((n) => (n.parent || '') === parent && n.byEvent);
    const all = model.nodes.filter((n) => (n.parent || '') === parent && !isDrawing(n) && !n.byEvent);
    const column = new Map();
    let now = all.filter((n) => n.type !== 'boundaryEvent' && !leads.some((f) => f.to === n.id));
    for (let i = 0; now.length; i++) {
      for (const n of now) column.set(n.id, i);
      const from = new Set(now.flatMap((n) => [n.id, ...all.filter((b) => b.attachedTo === n.id).map((b) => b.id)]));
      const next = new Set(leads.filter((f) => from.has(f.from)).map((f) => f.to));
      now = all.filter((n) => next.has(n.id) && !column.has(n.id));
    }
    const columns = [];
    for (const n of all) if (n.type !== 'boundaryEvent') (columns[column.get(n.id) || 0] ||= []).push(n);
    let x = left;
    let low = top;
    for (const some of columns.filter(Boolean)) {
      let y = top;
      let wide = 0;
      for (const n of some) {
        [n.w, n.h] = sizes[n.type] || [110, 80];
        if (n.type === 'subProcess') {
          const [r, b] = place(n.id, x + 30, y + 40);
          n.w = r - x;
          n.h = b - y;
        }
        n.x = x;
        n.y = y + Math.max(0, (80 - n.h) / 2);
        y += Math.max(80, n.h) + 50;
        wide = Math.max(wide, n.w);
      }
      x += wide + 90;
      low = Math.max(low, y);
    }
    for (const n of beside) {
      const [r, b] = place(n.id, left + 30, low + 40);
      Object.assign(n, { x: left, y: low, w: Math.max(r - left, 160), h: b - low });
      x = Math.max(x, left + n.w + 90);
      low += n.h + 50;
    }
    return [x - 60, low - 10];
  };
  const [right, low] = place('', 60, 60);
  for (const n of model.nodes)
    if (n.type === 'boundaryEvent') {
      const host = model.nodes.find((h) => h.id === n.attachedTo);
      [n.w, n.h] = sizes.boundaryEvent;
      if (!host) continue;
      n.x = host.x + host.w - 48;
      n.y = host.y + host.h - 18;
    }
  // The first pool is the process's own.
  const own = model.nodes.find((n) => n.type === 'participant');
  if (own) Object.assign(own, { x: 0, y: 20, w: right + 30, h: low });
  let x = 60;
  for (const n of model.nodes.filter((n) => isDrawing(n) && n !== own)) {
    [n.w, n.h] = [width(n), height(n)];
    [n.x, n.y] = [x, low + 60];
    x += n.w + 40;
  }
  return model;
}

export function svg(tag, attrs = {}, ...inside) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [k, v] of Object.entries(attrs)) if (v !== undefined && v !== null && v !== false) el.setAttribute(k, v);
  el.append(...inside.flat().filter(Boolean));
  return el;
}

// route is the way of an arrow between two elements, in right angles.
export function route(a, b) {
  const [ax, ay] = middle(a);
  const [bx, by] = middle(b);
  const right = a.x + width(a);
  const bottom = a.y + height(a);
  const under = b.y + height(b);
  if (a.type === 'boundaryEvent') {
    if (b.x > ax + 10 && by > bottom) return [[ax, bottom], [ax, by], [b.x, by]]; // prettier-ignore
    if (b.y > bottom + 10) return bend(ax, bottom, bx, b.y);
  }
  if (b.x >= right + 10) {
    if (Math.abs(ay - by) < 5) return [[right, ay], [b.x, ay]]; // prettier-ignore
    if (isGateway(a)) return [[ax, by > ay ? bottom : a.y], [ax, by], [b.x, by]]; // prettier-ignore
    if (isGateway(b)) return [[right, ay], [bx, ay], [bx, by > ay ? b.y : under]]; // prettier-ignore
    const half = (right + b.x) / 2;
    return [[right, ay], [half, ay], [half, by], [b.x, by]]; // prettier-ignore
  }
  if (b.y > bottom + 10) return bend(ax, bottom, bx, b.y);
  if (under < a.y - 10 && Math.abs(ax - bx) < width(a) + 60) return bend(ax, a.y, bx, under);
  const low = Math.max(bottom, under) + 30; // back, beneath both
  return [[ax, bottom], [ax, low], [bx, low], [bx, under]]; // prettier-ignore
}

const bend = (x, y, x2, y2) => (Math.abs(x - x2) < 2 ? [[x, y], [x, y2]] : [[x, y], [x, (y + y2) / 2], [x2, (y + y2) / 2], [x2, y2]]); // prettier-ignore

// edge is where the line from the middle of an element to a point leaves it.
function edge(n, [x, y]) {
  const [cx, cy] = middle(n);
  const [dx, dy] = [x - cx, y - cy];
  const by = Math.max(Math.abs(dx) / (width(n) / 2), Math.abs(dy) / (height(n) / 2), 0.001);
  return [cx + dx / by, cy + dy / by];
}

export function way(f, byID) {
  const [a, b] = [byID.get(f.from), byID.get(f.to)];
  if (f.points?.length > 1) return f.points;
  if (!a || !b) return null;
  return (f.kind ? [edge(a, middle(b)), edge(b, middle(a))] : route(a, b)).map((p) => p.map(Math.round));
}

// halfway is the middle of a line, for its name.
function halfway(points) {
  const long = points.slice(1).map((p, i) => Math.hypot(p[0] - points[i][0], p[1] - points[i][1]));
  let left = long.reduce((a, b) => a + b, 0) / 2;
  for (let i = 0; i < long.length; i++) {
    if (left <= long[i]) {
      const t = long[i] ? left / long[i] : 0;
      return [0, 1].map((k) => points[i][k] + (points[i + 1][k] - points[i][k]) * t);
    }
    left -= long[i];
  }
  return points[0];
}

function lines(text, most, rows) {
  const out = [''];
  for (const word of String(text).split(/\s+/)) {
    const last = out.length - 1;
    if (!out[last]) out[last] = word;
    else if ((out[last] + ' ' + word).length <= most) out[last] += ' ' + word;
    else out.push(word);
  }
  const cut = out.map((l) => (l.length > most + 2 ? l.slice(0, most + 1) + '…' : l));
  return cut.length > rows ? [...cut.slice(0, rows - 1), cut[rows - 1] + '…'] : cut;
}

const label = (x, y, all, attrs = {}) =>
  svg(
    'text',
    { x, y: y - (all.length - 1) * 7.5, 'text-anchor': 'middle', 'dominant-baseline': 'middle', ...attrs },
    all.map((l, i) => {
      const t = svg('tspan', { x, dy: i ? 15 : 0 });
      t.textContent = l;
      return t;
    }),
  );

// What is drawn inside, in a box of 16 by 16.
const icons = {
  userTask: 'M8 8a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7ZM1.5 15c0-4 2.5-6 6.5-6s6.5 2 6.5 6Z',
  manualTask: 'M2 14V7l3-5 1 1-1 4h8v2h-5M13 9v2H8m4 0v2H8m3 0v1H2',
  serviceTask: 'M8 5.2a2.8 2.8 0 1 0 0 5.6 2.8 2.8 0 0 0 0-5.6ZM8 1v2.5M8 12.5V15M1 8h2.5M12.5 8H15M3 3l1.8 1.8M11.2 11.2 13 13M3 13l1.8-1.8M11.2 4.8 13 3',
  businessRuleTask: 'M1 3h14v10H1ZM1 6h14M1 9.5h14M5 6v7',
  scriptTask: 'M4 1h10c-3 3-3 5-1 7s1 5-1 7H2c3-3 3-5 1-7s-1-5 1-7ZM5 5h5M5 8h5M6 11h5',
  message: 'M1 3h14v10H1ZM1 3l7 6 7-6',
  timer: 'M8 1a7 7 0 1 0 0 14A7 7 0 0 0 8 1ZM8 3.5V8l3 2',
  signal: 'M8 2l6.5 11h-13Z',
  error: 'M2 14 5.5 3l4 6L14 2l-3.5 11-4-6Z',
  conditional: 'M3 1h10v14H3ZM5 4.5h6M5 8h6M5 11.5h6',
  escalation: 'M8 1l5 13-5-5-5 5Z',
  compensate: 'M8 3v10L2 8ZM14 3v10L8 8Z',
  cancel: 'M3 5l2-2 3 3 3-3 2 2-3 3 3 3-2 2-3-3-3 3-2-2 3-3Z',
  link: 'M1 6h8V3l6 5-6 5v-3H1Z',
  terminate: 'M8 2a6 6 0 1 0 0 12A6 6 0 0 0 8 2Z',
  exclusiveGateway: 'M3 3l10 10M13 3 3 13',
  parallelGateway: 'M8 1v14M1 8h14',
  inclusiveGateway: 'M8 2a6 6 0 1 0 0 12A6 6 0 0 0 8 2Z',
  eventBasedGateway: 'M8 0a8 8 0 1 0 0 16A8 8 0 0 0 8 0ZM8 3l5 3.7-2 5.8H5L3 6.7Z',
};

const icon = (name, x, y, full, size = 16) =>
  icons[name] && svg('path', { d: icons[name], class: full ? 'icon full' : 'icon', transform: `translate(${x} ${y}) scale(${size / 16})` });

// repeats is whether a loop goes on by a condition, and not over a list.
export const repeats = (l) => !!l && !l.over && (l.while !== undefined || l.most !== undefined);

export function shape(n) {
  const [w, t] = [width(n), height(n)];
  const [cx, cy] = [w / 2, t / 2];
  const kind = n.event?.kind;
  if (isEvent(n)) {
    const twice = !['startEvent', 'endEvent'].includes(n.type);
    const soft = n.keepsRunning ? '4 3' : null;
    const full = n.type === 'endEvent' || n.type === 'intermediateThrowEvent';
    return [
      svg('circle', { class: n.type === 'endEvent' ? 'shape thick' : 'shape', cx, cy, r: cx - 1, 'stroke-dasharray': soft }),
      twice && svg('circle', { class: 'line', cx, cy, r: cx - 4, 'stroke-dasharray': soft }),
      icon(kind, cx - 8, cy - 8, full),
      n.name && label(cx, t + 11 + (lines(n.name, 18, 3).length - 1) * 7.5, lines(n.name, 18, 3), { class: 'beside' }),
    ];
  }
  if (isGateway(n))
    return [
      svg('path', { class: 'shape', d: `M${cx} 0 ${w} ${cy} ${cx} ${t} 0 ${cy}Z` }),
      icon(n.type, cx - 9, cy - 9, false, 18),
      n.name && label(cx, -8 - (lines(n.name, 20, 3).length - 1) * 7.5, lines(n.name, 20, 3), { class: 'beside' }),
    ];
  switch (n.type) {
    case 'participant':
    case 'lane':
      return [
        svg('rect', { class: 'shape room', width: w, height: t }),
        svg('path', { class: 'line', d: `M30 0V${t}` }),
        label(0, 0, lines(title(n), Math.max(8, Math.floor(t / 8)), 2), { transform: `translate(15 ${cy}) rotate(-90)` }),
      ];
    case 'group':
      return [svg('rect', { class: 'line hollow', width: w, height: t, rx: 8, 'stroke-dasharray': '8 4 2 4' })];
    case 'textAnnotation':
      return [
        svg('rect', { class: 'hit', width: w, height: t }),
        svg('path', { class: 'line', d: `M12 0H0V${t}H12` }),
        label(cx + 4, cy, lines(n.name || 'Тайлбар', Math.floor(w / 7.5), Math.max(1, Math.floor(t / 15)))),
      ];
    case 'dataObjectReference':
      return [
        svg('path', { class: 'shape', d: `M0 0H${w - 12}L${w} 12V${t}H0ZM${w - 12} 0V12H${w}` }),
        n.name && label(cx, t + 11, lines(n.name, 18, 2), { class: 'beside' }),
      ];
    case 'dataStoreReference':
      return [
        svg('path', { class: 'shape', d: `M0 8C0 -2 ${w} -2 ${w} 8V${t - 8}C${w} ${t + 2} 0 ${t + 2} 0 ${t - 8}ZM0 8C0 18 ${w} 18 ${w} 8` }),
        n.name && label(cx, t + 11, lines(n.name, 18, 2), { class: 'beside' }),
      ];
  }
  const mark = n.type === 'sendTask' || n.type === 'receiveTask' ? 'message' : n.type;
  const round = repeats(n.loop) ? 'M4 -3A5 5 0 1 0 5 1M4 -7V-3H0' : n.loop?.sequential ? 'M-6 -4H6M-6 0H6M-6 4H6' : 'M-4 -6V6M0 -6V6M4 -6V6';
  const loop = [
    n.loop && svg('path', { class: 'icon', d: round, transform: `translate(${cx - (n.undoes ? 10 : 0)} ${t - 11})` }),
    n.undoes && icon('compensate', cx + (n.loop ? 2 : -7), t - 18, false, 14),
  ];
  const box = svg('rect', {
    class: n.type === 'callActivity' ? 'shape thick' : n.type === 'subProcess' ? 'shape room' : 'shape',
    width: w,
    height: t,
    rx: 10,
    'stroke-dasharray': n.byEvent ? '2 4' : null,
  });
  if (n.type === 'subProcess') {
    const twice = n.transaction && svg('rect', { class: 'line hollow', x: 4, y: 4, width: w - 8, height: t - 8, rx: 7 });
    return [box, twice, label(cx, 14, lines(title(n), Math.floor(w / 8), 1)), ...loop];
  }
  return [box, icon(mark, 6, 6, n.type === 'sendTask', 14), ...loop, label(cx, cy + 5, lines(title(n), Math.floor(w / 7.5), 4))];
}

// draw makes the picture. look says for an element which class it gets and what
// is told about it: {class, note, badge}.
export function draw(model, { look = () => ({}), zoom = 1, over = [] } = {}) {
  const byID = new Map(model.nodes.map((n) => [n.id, n]));
  const depth = (n) => {
    let d = 0;
    for (let up = byID.get(n.parent); up && d < 50; up = byID.get(up.parent)) d++;
    return d;
  };
  const layer = (n) => (n.type === 'participant' ? -4 : n.type === 'lane' ? -3 : n.type === 'group' ? -2 : depth(n) * 2 + (n.type === 'boundaryEvent' ? 1 : 0));
  const order = [...model.nodes].sort((a, b) => layer(a) - layer(b));

  let [x1, y1, x2, y2] = [0, 0, 600, 300];
  for (const n of model.nodes) {
    x1 = Math.min(x1, n.x - 30);
    y1 = Math.min(y1, n.y - 40);
    x2 = Math.max(x2, n.x + width(n) + 80);
    y2 = Math.max(y2, n.y + height(n) + 80);
  }
  const arrow = (id, d, cls) =>
    svg(
      'marker',
      { id, viewBox: '0 0 10 10', refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: 'auto-start-reverse' },
      svg('path', { d, class: cls }),
    );
  const root = svg(
    'svg',
    {
      class: 'diagram',
      viewBox: `${x1} ${y1} ${x2 - x1} ${y2 - y1}`,
      width: (x2 - x1) * zoom,
      height: (y2 - y1) * zoom,
      role: 'group',
      'aria-label': `Диаграмм: ${model.name}`,
    },
    svg('defs', {}, arrow('arrow', 'M0 0 10 5 0 10Z', 'tip'), arrow('hollow', 'M1 1 9 5 1 9Z', 'tip open')),
  );

  const flow = (f) => {
    const points = way(f, byID);
    if (!points) return null;
    const { class: cls = '', note } = look(f);
    const d = 'M' + points.map((p) => p.join(' ')).join('L');
    const from = byID.get(f.from);
    const usual = !f.kind && from?.default === f.id;
    const [x, y] = halfway(points);
    const text = f.name || (f.condition && !f.kind ? f.condition : '');
    const g = svg(
      'g',
      { class: `flow ${f.kind || 'sequence'} ${cls}`, 'data-id': f.id },
      svg('path', { class: 'hit', d }),
      svg('path', { class: 'line', d, 'marker-end': f.kind === 'association' ? null : f.kind === 'message' ? 'url(#hollow)' : 'url(#arrow)' }),
      usual &&
        svg('path', {
          class: 'line',
          d: 'M-4 5 4 -5',
          transform: `translate(${points[0][0] + Math.sign(points[1][0] - points[0][0]) * 10} ${points[0][1] + Math.sign(points[1][1] - points[0][1]) * 10})`,
        }),
      text && label(x, y - 9, lines(text, 24, 2), { class: f.name ? 'beside' : 'beside code' }),
    );
    g.dataset.says = `Сум: ${from ? title(from) : f.from} → ${byID.get(f.to) ? title(byID.get(f.to)) : f.to}${note ? `, ${note}` : ''}`;
    return g;
  };
  const node = (n) => {
    const { class: cls = '', note, badge } = look(n);
    const g = svg(
      'g',
      { class: `node ${n.type} ${cls}`, 'data-id': n.id, transform: `translate(${n.x} ${n.y})` },
      shape(n),
      badge && svg('g', { class: 'badge', transform: `translate(${width(n)} 0)` }, svg('circle', { r: 9 }), label(0, 0.5, [badge])),
    );
    g.dataset.says = `${called(n)}: ${title(n)}${note ? `, ${note}` : ''}`;
    return g;
  };
  // An arrow is above what it is inside of, and below what it connects.
  const flowDepth = (f) => Math.max(...[f.from, f.to].map((id) => (byID.get(id) ? depth(byID.get(id)) : 0))) * 2 - 0.5;
  const all = [...order.map((n) => [layer(n), node(n)]), ...model.flows.map((f) => [flowDepth(f), flow(f)])].filter(([, el]) => el);
  all.sort((a, b) => a[0] - b[0]);
  root.append(...all.map(([, el]) => el), ...over);
  for (const [, el] of all) el.prepend(svg('title'));
  for (const [, el] of all) el.firstChild.textContent = el.dataset.says;
  return root;
}
