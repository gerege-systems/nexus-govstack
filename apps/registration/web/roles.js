// How an application is processed: the roles it goes through, drawn from left
// to right, and what each may do.
import { fill, h, button, select, labelled } from './ui.js';
import { bind, chooser, freshID, idLine, mn, pieces } from './edit.js';
import { builder } from './forms.js';
import { need } from './designer.js';

const ns = 'http://www.w3.org/2000/svg';
const svg = (tag, props, ...inside) => {
  const el = document.createElementNS(ns, tag);
  for (const [k, v] of Object.entries(props)) if (v !== null && v !== undefined) el.setAttribute(k, v);
  el.append(...inside);
  return el;
};
const wide = 170;
const high = 52;
const across = 250;
const down = 92;
const outcomes = { approved: 'зөвшөөрвөл', sentBack: 'буцаавал', rejected: 'татгалзвал' };

// flow draws the roles. Each stands one step further than the earliest that
// leads to it.
export function flow(s, chosen, pick) {
  const level = new Map(s.start.map((id) => [id, 1]));
  let round = [...s.start];
  while (round.length) {
    const next = [];
    for (const id of round) {
      const r = s.roles.find((x) => x.id === id);
      for (const to of r?.approved?.to || []) {
        if (to === 'end' || level.has(to)) continue;
        level.set(to, level.get(id) + 1);
        next.push(to);
      }
    }
    round = next;
  }
  const last = Math.max(1, ...level.values()) + 1;
  const rows = {};
  const nodes = new Map();
  const put = (id, x, text, about) => {
    rows[x] = (rows[x] ?? -1) + 1;
    nodes.set(id, { x: 20 + x * across, y: 20 + rows[x] * down, text, about });
  };
  put('start', 0, 'Иргэн', 'өргөдөл илгээнэ');
  for (const r of s.roles) put(r.id, level.get(r.id) ?? 1, mn(r.name) || r.id, r.kind === 'bot' ? 'автомат' : (r.groups || []).join(', ') || 'бүлэггүй');
  put('end', last, 'Төгсгөл', '');

  const width = 20 + last * across + wide + 20;
  const depth = 20 + Math.max(...Object.values(rows)) * down + high + 50;
  const g = svg('g', {});
  const arrow = (from, to, kind, n) => {
    const a = nodes.get(from);
    const b = nodes.get(to);
    if (!a || !b) return;
    const lane = 14 + n * 12;
    const path =
      b.x > a.x
        ? `M${a.x + wide},${a.y + lane} C${a.x + wide + 45},${a.y + lane} ${b.x - 45},${b.y + lane} ${b.x - 2},${b.y + lane}`
        : `M${a.x + wide / 2 + lane},${a.y + high} C${a.x + wide / 2 + lane},${a.y + high + 34} ${b.x + wide / 2 + lane},${b.y + high + 34} ${b.x + wide / 2 + lane},${b.y + high + 2}`;
    const title = svg('title', {});
    title.textContent = `${a.text}: ${outcomes[kind] || 'илгээмэгц'} ${b.text}`;
    g.append(svg('path', { d: path, class: `flow ${kind}`, 'marker-end': `url(#tip-${kind})` }, title));
  };
  s.start.forEach((to) => arrow('start', to, 'approved', 0));
  for (const r of s.roles) {
    Object.keys(outcomes).forEach((kind, n) => {
      if (!r[kind]) return;
      const to = r[kind].to || [];
      (to.length ? to : ['start']).forEach((x) => arrow(r.id, x, kind, n));
    });
  }
  for (const [id, n] of nodes) {
    const role = !['start', 'end'].includes(id);
    const cut = (t, m) => (t.length > m ? `${t.slice(0, m - 1)}…` : t);
    const name = svg('text', { x: 12, y: 22 });
    name.textContent = cut(n.text, 21);
    const about = svg('text', { x: 12, y: 40, class: 'about' });
    about.textContent = cut(n.about, 24);
    const title = svg('title', {});
    title.textContent = `${n.text}. ${n.about}`;
    const el = svg('g', { transform: `translate(${n.x},${n.y})`, class: `node ${role ? 'role' : ''} ${id === chosen ? 'chosen' : ''}`, tabindex: role ? 0 : null, role: role ? 'button' : null, 'aria-label': role ? n.text : null }, title, svg('rect', { width: wide, height: high, rx: 8 }), name, about); // prettier-ignore
    if (role) {
      el.addEventListener('click', () => pick(id));
      el.addEventListener('keydown', (e) => ['Enter', ' '].includes(e.key) && (e.preventDefault(), pick(id)));
    }
    g.append(el);
  }
  const tips = Object.keys(outcomes).map((k) =>
    svg(
      'marker',
      { id: `tip-${k}`, class: `tip ${k}`, viewBox: '0 0 10 10', refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: 'auto-start-reverse' },
      svg('path', { d: 'M0,0 L10,5 L0,10 z' }),
    ),
  );
  return h(
    'div',
    { className: 'canvas scroll', tabIndex: 0, role: 'region', 'aria-label': 'Өргөдлийн зам' },
    svg('svg', { width, height: depth, class: 'diagram' }, svg('defs', {}, ...tips), g),
  );
}

export function rolesView(view, d) {
  const s = d.s;
  const names = s.roles.map((r) => [r.id, mn(r.name) || r.id]);
  const all = s.registrations.map((r) => [r.id, mn(r.name) || r.id]);
  const results = [...new Set(s.registrations.flatMap((r) => (r.results || []).map((g) => g.document)))].map((id) => [
    id,
    mn(s.documents?.find((x) => x.id === id)?.name) || id,
  ]);
  const groups = d.known.groups.map((g) => [g, g]);
  const again = () => d.soon();
  // An element of a role may be what is open.
  const inside = (list, id) => list?.some((e) => e.id === id || inside(e.elements, id));
  const holder = s.roles.find((r) => inside(r.elements, d.part));
  if (holder) {
    d.element = d.part;
    d.part = holder.id;
  }
  const outcome = (r, kind, label, hint) => {
    const o = r[kind];
    const on = select([['', 'Ингэж шийдвэрлэхгүй'], ['yes', 'Тийм']], o ? 'yes' : '', {
      onchange: () => {
        if (on.value) r[kind] = kind === 'sentBack' ? {} : { to: ['end'] };
        else delete r[kind];
        d.changed();
        d.redraw();
      },
    }); // prettier-ignore
    if (!o) return labelled(label, on);
    const b = bind(o, d);
    const to = [...names.filter(([id]) => id !== r.id), ...(kind === 'sentBack' ? [] : [['end', 'Төгсгөл']])];
    return [labelled(label, on), b.many(hint, 'to', to, again)];
  };
  chooser(d, view, {
    list: () => s.roles,
    name: (r) => mn(r.name) || r.id,
    empty: 'Алхам алга.',
    add: [
      [
        'Ажилтны алхам нэмэх',
        () => ({ id: freshID(s, 'role'), name: { mn: 'Шинэ алхам' }, kind: 'human', approved: { to: ['end'] }, rejected: { to: ['end'] }, sentBack: {} }),
      ],
      [
        'Автомат алхам нэмэх',
        () => ({ id: freshID(s, 'role'), name: { mn: 'Автомат алхам' }, kind: 'bot', action: s.actions?.[0]?.id || '', approved: { to: ['end'] } }),
      ],
    ],
    extra: [
      flow(s, (s.roles.find((r) => r.id === d.part) || s.roles[0])?.id, (id) => ((d.part = id), d.redraw())),
      h(
        'p',
        { className: 'hint' },
        h('span', { className: 'key-approved' }, '━ зөвшөөрвөл'),
        '  ',
        h('span', { className: 'key-sentBack' }, '┅ буцаавал'),
        '  ',
        h('span', { className: 'key-rejected' }, '━ татгалзвал'),
      ),
      bind(s, d).many('Өргөдлийг эхлээд хэн авах', 'start', names, again),
    ],
    panel: (r) => {
      const b = bind(r, d);
      const human = r.kind !== 'bot';
      return [
        b.words('Нэр', 'name', '', 0, again),
        idLine(r, 'role', d),
        human
          ? [b.many('Аль бүлгийн ажилтан', 'groups', groups), !groups.length && h('p', { className: 'hint' }, 'Бүлгийг Хүмүүс хэсэгт нэмнэ.')]
          : b.pick(
              'Хийх үйлдэл',
              'action',
              [['', 'Сонгоно уу'], ...(s.actions || []).map((a) => [a.id, mn(a.name) || a.id])],
              'Бүх үе нь амжилттай бол зөвшөөрнө, амжилтгүй бол татгалзана.',
            ),
        b.pick('Байгууллага', 'entity', [['', 'Сонгоогүй'], ...d.known.institutions.map((i) => [i.id, mn(i.name)])]),
        all.length > 1 && b.many('Аль бүртгэлийг хариуцах (сонгоогүй бол бүгдийг)', 'registrations', all),
        b.number('Хугацаа, хоног', 'days', '', { min: 0, step: 1 }),
        b.when('Хэзээ хэрэгтэй алхам'),
        b.tick('Бусад алхам дуусахыг хүлээнэ', 'waitForOthers'),
        h('h3', {}, 'Шийдвэр'),
        outcome(r, 'approved', 'Зөвшөөрч болно', 'Зөвшөөрвөл хаашаа'),
        outcome(r, 'sentBack', 'Буцааж болно', 'Буцаавал хаашаа (сонгоогүй бол иргэнд)'),
        outcome(r, 'rejected', 'Татгалзаж болно', 'Татгалзвал хаашаа'),
        human && [
          h('h3', {}, 'Юу хийж болох'),
          results.length > 0 && b.many('Олгох баримт', 'gives', results),
          b.tick('Өөр дээрээ авсны дараа шийдвэрлэнэ', 'claim'),
          b.tick('Иргэний бичсэнийг засаж болно', 'edits', 'Юу байсныг иргэнд харуулна.'),
          b.tick('Бэлэн мөнгө авна', 'cash'),
          pieceOfNeeds(d, r),
          h('h3', {}, 'Ажилтны бөглөх маягт'),
          roleForm(d, r),
        ],
      ];
    },
  });
}

const pieceOfNeeds = (d, r) => {
  const { add, make, each } = need(d);
  return pieces('Ажилтны нэмэх баримт', r, 'documents', d, { add, make, each });
};

function roleForm(d, r) {
  r.elements ||= [];
  const pick = (id) => {
    d.element = id;
    d.redraw();
  };
  const built = builder(d, r.elements, { at: () => d.element, pick, own: true });
  const box = h('div', { className: 'role-form' });
  fill(
    box,
    h('details', {}, h('summary', {}, 'Нэмэх зүйл'), built.palette),
    built.canvas,
    built.panel &&
      h(
        'div',
        { className: 'inside' },
        built.panel,
        button('Хаах', () => pick('')),
      ),
  );
  return box;
}
