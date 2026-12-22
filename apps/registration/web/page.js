// Certificates and letters: a page in millimetres, on which things are put by
// dragging them, or with the arrow keys.
import { button, h, labelled, select } from './ui.js';
import { bind, chooser, freshID, mn } from './edit.js';
import { picture } from './forms.js';

const sizes = { A4: [210, 297], A5: [148, 210], card: [85.6, 54] };
const kinds = { text: 'Текст', image: 'Зураг', qr: 'QR код', line: 'Шугам', box: 'Хүрээ', group: 'Бүлэг' };
const blanks = {
  text: { w: 80, size: 12, text: { mn: 'Текст' } },
  image: { w: 30, h: 30 },
  qr: { w: 30, h: 30, text: '{certificate.url}' },
  line: { w: 80, h: 0 },
  box: { w: 80, h: 40 },
  group: { items: [] },
};

const everyItem = (list) => list.flatMap((i) => [i, ...everyItem(i.items || [])]);
const listOf = (list, item) => (list.includes(item) ? list : list.map((i) => i.items && listOf(i.items, item)).find(Boolean));

export function templatesView(view, d) {
  d.s.templates ||= [];
  chooser(d, view, {
    list: () => d.s.templates,
    name: (t) => mn(t.name) || t.id,
    empty: 'Загвар алга. Гэрчилгээ, албан бичгийг загвараас автоматаар гаргана.',
    add: [['Загвар нэмэх', () => ({ id: freshID(d.s, 'template'), name: { mn: 'Гэрчилгээ' }, size: 'A4', items: [] })]],
    panel: (t) => template(d, t),
  });
}

function template(d, t) {
  const b = bind(t, d);
  const again = () => d.soon();
  let [wide, high] = sizes[t.size || 'A4'];
  if (t.landscape && t.size !== 'card') [wide, high] = [high, wide];
  const scale = Math.min(720 / wide, 4.5);
  t.items ||= [];
  const all = everyItem(t.items);
  const chosen = all.find((i) => i.id === d.item);
  const page = h('div', { className: 'page' });
  page.style.width = `${wide * scale}px`;
  page.style.height = `${high * scale}px`;

  const pick = (id) => {
    d.item = id;
    d.redraw();
  };
  const round = (n) => Math.max(0, Math.round(n * 2) / 2);

  const draw = (i) => {
    const el = h('div', {
      className: `item ${i.type} ${i === chosen ? 'chosen' : ''}`,
      tabIndex: 0,
      role: 'button',
      'aria-label': `${kinds[i.type]}: ${mn(i.text) || i.name || i.id}`,
    });
    const lay = () => {
      el.style.left = `${i.x * scale}px`;
      el.style.top = `${i.y * scale}px`;
      if (i.type !== 'group') {
        el.style.width = `${Math.max((i.w || (i.type === 'text' ? wide - i.x : 15)) * scale, 2)}px`;
        if (i.type !== 'text') el.style.height = `${Math.max((i.h || (i.type === 'line' ? 0 : 15)) * scale, 2)}px`;
      }
    };
    lay();
    if (i.color) el.style.color = i.color;
    if (i.type === 'text') {
      el.style.fontSize = `${(i.size || 11) * 0.3528 * scale}px`;
      el.style.fontWeight = i.bold ? 700 : 400;
      el.style.textAlign = i.align || 'left';
      el.textContent = mn(i.text);
    } else if (i.type === 'image' && i.image) el.append(h('img', { src: `/pictures/${i.image}`, alt: '', draggable: false }));
    else if (i.type === 'qr') el.textContent = 'QR';
    else if (i.type === 'group') el.append(...i.items.map(draw));

    el.addEventListener('pointerdown', (event) => {
      event.stopPropagation();
      event.preventDefault();
      el.focus();
      const from = { x: event.clientX, y: event.clientY, ix: i.x, iy: i.y };
      const moving = (e) => {
        i.x = round(from.ix + (e.clientX - from.x) / scale);
        i.y = round(from.iy + (e.clientY - from.y) / scale);
        lay();
      };
      const done = () => {
        removeEventListener('pointermove', moving);
        d.changed();
        pick(i.id);
      };
      addEventListener('pointermove', moving);
      addEventListener('pointerup', done, { once: true });
    });
    el.addEventListener('keydown', (event) => {
      const by = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[event.key];
      if (event.key === 'Enter') pick(i.id);
      if (!by) return;
      event.preventDefault();
      event.stopPropagation();
      i.x = Math.max(0, i.x + by[0]);
      i.y = Math.max(0, i.y + by[1]);
      lay();
      d.changed();
    });
    return el;
  };
  page.append(...t.items.map(draw));

  const add = (type) => {
    const list = chosen?.type === 'group' ? chosen.items : t.items;
    const one = { id: freshID(d.s, 'item'), type, x: 15, y: 15, ...JSON.parse(JSON.stringify(blanks[type])) };
    list.push(one);
    d.changed();
    pick(one.id);
  };
  return [
    h('div', { className: 'pair' }, b.words('Нэр', 'name', '', 0, again), b.pick('Хэмжээ', 'size', [['A4', 'A4'], ['A5', 'A5'], ['card', 'Карт']], '', again), t.size !== 'card' && b.tick('Хэвтээ', 'landscape', '', again)), // prettier-ignore
    h(
      'div',
      { className: 'row' },
      Object.entries(kinds).map(([type, text]) => button(text, () => add(type))),
      button('PDF-ээр харах', async () => {
        const res = await d.api('/v1/print', 'POST', { service: d.s, template: t.id, values: d.tried?.values || {} }, {}, true);
        const url = URL.createObjectURL(await res.blob());
        h('a', { href: url, download: `${t.id}.pdf` }).click();
        setTimeout(() => URL.revokeObjectURL(url), 10_000);
      }, 'outline'), // prettier-ignore
    ),
    h('div', { className: 'paper' }, h('div', { className: 'scroll' }, page), h('div', { className: 'panel' }, chosen ? itemPanel(d, t, chosen, pick) : h('p', { className: 'hint' }, 'Зүйлээ сонгоно уу. Чирж, эсвэл сумтай товчоор зөөнө. Утгыг хаалтад бичнэ: {company_name}, {certificate.number}, {certificate.date}, {certificate.until}, {certificate.code}, {certificate.url}.'))), // prettier-ignore
  ];
}

function itemPanel(d, t, i, pick) {
  const b = bind(i, d);
  const again = () => d.soon();
  const mm = (label, key) => {
    const el = b.number(label, key, '', { min: 0, step: 0.5 });
    el.addEventListener('change', () => {
      i[key] ??= 0;
      again();
    });
    return el;
  };
  const list = listOf(t.items, i);
  const groups = everyItem(t.items).filter((g) => g.type === 'group' && g !== i && !everyItem(i.items || []).includes(g));
  const at = groups.find((g) => g.items === list)?.id || '';
  const color = h('input', {
    type: 'color',
    value: i.color || '#000000',
    onchange: () => {
      b.put('color', color.value === '#000000' ? '' : color.value);
      again();
    },
  });
  const inside = select([['', 'Бүлэггүй'], ...groups.map((g) => [g.id, g.name || g.id])], at, {
    onchange: () => {
      list.splice(list.indexOf(i), 1);
      (groups.find((g) => g.id === inside.value)?.items || t.items).push(i);
      d.changed();
      again();
    },
  });
  return [
    h('h3', {}, kinds[i.type]),
    i.type === 'group' && b.line('Нэр', 'name', '', {}, again),
    ['text', 'qr'].includes(i.type) && b.words(i.type === 'qr' ? 'Юу бичсэн' : 'Текст', 'text', '', i.type === 'text' ? 3 : 0, again),
    i.type === 'image' && picture(d, i, 'image'),
    h('div', { className: 'pair' }, mm('Зүүнээс, мм', 'x'), mm('Дээрээс, мм', 'y')),
    i.type !== 'group' && h('div', { className: 'pair' }, mm('Өргөн, мм', 'w'), i.type !== 'text' && mm('Өндөр, мм', 'h')),
    i.type === 'text' && [
      h('div', { className: 'pair' }, b.number('Үсгийн хэмжээ', 'size', '', { min: 4, max: 200 }), b.pick('Зэрэгцүүлэх', 'align', [['', 'Зүүн'], ['center', 'Гол'], ['right', 'Баруун']], '', again)), // prettier-ignore
      b.tick('Тод', 'bold', '', again),
    ],
    !['image', 'group', 'qr'].includes(i.type) && labelled('Өнгө', color),
    groups.length > 0 && labelled('Аль бүлэгт', inside),
    b.when('Хэзээ харагдах'),
    button('Устгах', () => {
      list.splice(list.indexOf(i), 1);
      d.changed();
      pick('');
    }, 'quiet danger'), // prettier-ignore
  ];
}
