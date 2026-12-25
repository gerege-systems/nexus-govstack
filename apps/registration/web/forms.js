// The screens of a service: elements are dragged to their places, or put there
// with the keyboard, and are filled in as people will on the other side.
import { fields } from '/portal/files/form.js';
import { api, area, base64, button, fill, guard, h, labelled, pairsText, readPairs, say, select } from './ui.js';
import { bind, freshID, idLine, mn } from './edit.js';
import { optionsHint, optionsText, readOptions } from './settings.js';

export const types = {
  text: 'Богино текст', paragraph: 'Урт текст', number: 'Тоо', date: 'Огноо', checkbox: 'Тийм / үгүй', select: 'Жагсаалтаас', radio: 'Нэгийг сонгох', checkboxes: 'Хэдийг ч сонгох', email: 'Имэйл', phone: 'Утас', table: 'Хүснэгт', block: 'Бүлэг', info: 'Тайлбар', image: 'Зураг', button: 'Товч',
}; // prettier-ignore
const kinds = { guide: 'Танилцуулга', form: 'Маягт', documents: 'Баримт', payment: 'Төлбөр', send: 'Илгээх' };
const screenNames = { guide: { mn: 'Танилцуулга', en: 'Guide' }, form: { mn: 'Мэдээлэл', en: 'Details' }, documents: { mn: 'Баримт', en: 'Documents' }, payment: { mn: 'Төлбөр', en: 'Payment' }, send: { mn: 'Илгээх', en: 'Send' } }; // prettier-ignore
const choosing = ['select', 'radio', 'checkboxes'];
const notColumns = ['table', 'block', 'info', 'image', 'button'];

const make = (d, type) => {
  const e = { id: freshID(d.s, type === 'block' ? 'block' : 'field'), type };
  if (type === 'info') e.text = { mn: 'Тайлбар' };
  else if (type !== 'image') e.label = { mn: types[type] };
  if (type === 'table') e.elements = [{ id: 'column_1', type: 'text', label: { mn: 'Багана' } }];
  if (choosing.includes(type)) e.options = [{ value: 'a', label: { mn: 'Эхний' } }, { value: 'b', label: { mn: 'Хоёр дахь' } }]; // prettier-ignore
  return e;
};

// find gives the list that an element stands in.
function find(list, id, above = null) {
  for (const e of list) {
    if (e.id === id) return { list, e, above };
    const inside = e.type === 'block' && find((e.elements ||= []), id, e);
    if (inside) return inside;
  }
  return null;
}
const holds = (e, list) => e.elements === list || !!e.elements?.some((x) => holds(x, list));

let dragged = null; // {type} from the palette, or {id}

// builder edits a list of elements: of a screen, or of a role. at() and pick()
// are the one whose panel is open.
export function builder(d, elements, { at, pick, own = false }) {
  const place = (list, i) => {
    const what = dragged;
    dragged = null;
    if (!what) return;
    let e;
    if (what.type) e = make(d, what.type);
    else {
      const from = find(elements, what.id);
      if (!from || holds(from.e, list)) return;
      const was = from.list.indexOf(from.e);
      from.list.splice(was, 1);
      if (from.list === list && was < i) i--;
      e = from.e;
    }
    list.splice(i, 0, e);
    d.changed();
    pick(e.id);
  };

  // slots is a list with a place to drop before each and at the end.
  const slots = (list) => {
    const el = h('ol', { className: 'slots' });
    const where = (event) => {
      const cards = [...el.children].filter((c) => c.matches('li.card'));
      const i = cards.findIndex((c) => {
        const r = c.getBoundingClientRect();
        return event.clientY < r.top + r.height / 2;
      });
      return [i < 0 ? cards.length : i, cards];
    };
    const clear = () => document.querySelectorAll('.drop').forEach((x) => x.classList.remove('drop', 'last'));
    el.addEventListener('dragover', (event) => {
      if (!dragged) return;
      event.preventDefault();
      event.stopPropagation();
      clear();
      const [i, cards] = where(event);
      if (cards[i]) cards[i].classList.add('drop');
      else el.classList.add('drop', 'last');
    });
    el.addEventListener('drop', guard((event) => {
      event.preventDefault();
      event.stopPropagation();
      clear();
      place(list, where(event)[0]);
    })); // prettier-ignore
    fill(el, list.map(card), list.length === 0 && h('li', { className: 'hint' }, 'Энд чирж тавина.')); // prettier-ignore
    return el;
  };

  const notes = (e) =>
    [types[e.type], e.required && 'заавал', e.when && 'нөхцөлтэй', e.formula && 'тооцно', e.claim && 'нэвтрэлтээс', e.half && 'хагас']
      .filter(Boolean)
      .join(' · ');

  function card(e) {
    const b = h(
      'button',
      {
        type: 'button',
        className: 'name',
        'aria-current': e.id === at() ? 'true' : null,
        onclick: () => pick(e.id),
        onkeydown: (event) => {
          const by = { ArrowUp: -1, ArrowDown: 1 }[event.key];
          if (!event.altKey || !by) return;
          event.preventDefault();
          shift(e.id, by);
        },
      },
      h('strong', {}, (e.type === 'info' ? mn(e.text) : mn(e.label)) || e.id),
      h('small', {}, notes(e)),
    );
    const el = h(
      'li',
      { className: `card ${d.wrong(e.id) ? 'wrong' : ''} ${e.half ? 'half' : ''}`, draggable: true },
      b,
      e.type === 'block' && slots((e.elements ||= [])),
    );
    el.addEventListener('dragstart', (event) => {
      event.stopPropagation();
      dragged = { id: e.id };
      event.dataTransfer.effectAllowed = 'move';
      event.dataTransfer.setData('text/plain', e.id);
    });
    el.addEventListener('dragend', () => (dragged = null));
    return el;
  }

  // shift moves an element past its neighbour, into a block or out of one.
  function shift(id, by) {
    const f = find(elements, id);
    const i = f.list.indexOf(f.e);
    const next = f.list[i + by];
    f.list.splice(i, 1);
    if (next?.type === 'block' && f.e.type !== 'block') next.elements.splice(by > 0 ? 0 : next.elements.length, 0, f.e);
    else if (next) f.list.splice(i + by, 0, f.e);
    else if (f.above) {
      const up = find(elements, f.above.id);
      up.list.splice(up.list.indexOf(f.above) + (by > 0 ? 1 : 0), 0, f.e);
    } else f.list.splice(i, 0, f.e);
    d.changed();
    pick(id);
    document.querySelector('.card [aria-current="true"]')?.focus();
  }

  const palette = h(
    'div',
    { className: 'palette', role: 'group', 'aria-label': 'Нэмэх зүйл' },
    Object.entries(types)
      .filter(([type]) => !own || type !== 'image')
      .map(([type, text]) => {
        const b = button(text, () => {
          dragged = { type };
          const f = at() && find(elements, at());
          if (!f) place(elements, elements.length);
          else if (f.e.type === 'block' && type !== 'block') place(f.e.elements, f.e.elements.length);
          else place(f.list, f.list.indexOf(f.e) + 1);
        });
        b.draggable = true;
        b.addEventListener('dragstart', (event) => {
          dragged = { type };
          event.dataTransfer.setData('text/plain', type);
        });
        b.addEventListener('dragend', () => (dragged = null));
        return b;
      }),
  );

  const f = at() && find(elements, at());
  const panel = f
    ? [
        elementPanel(d, f.e, own),
        h(
          'div',
          { className: 'row' },
          button('Дээш', () => shift(f.e.id, -1)),
          button('Доош', () => shift(f.e.id, 1)),
          button('Хувилах', () => {
            const copy = JSON.parse(JSON.stringify(f.e));
            const i = f.list.indexOf(f.e) + 1;
            f.list.splice(i, 0, copy);
            const again = (e) => {
              e.id = ''; // it gives way for the next
              e.id = freshID(d.s, e.type === 'block' ? 'block' : 'field');
              if (e.type === 'block') e.elements?.forEach(again);
            };
            again(copy);
            d.changed();
            pick(copy.id);
          }),
          button('Устгах', () => {
            f.list.splice(f.list.indexOf(f.e), 1);
            d.changed();
            pick('');
          }, 'quiet danger'), // prettier-ignore
        ),
      ]
    : null;
  return { palette, canvas: slots(elements), panel };
}

function elementPanel(d, e, own, column = false) {
  const b = bind(e, d);
  const again = () => d.soon();
  const registrations = d.s.registrations.map((r) => [r.id, mn(r.name) || r.id]);
  const actions = [['', 'Үгүй'], ...(d.s.actions || []).map((a) => [a.id, mn(a.name) || a.id])];
  const isField = !['block', 'info', 'image', 'button'].includes(e.type);
  const kind = select(Object.entries(types).filter(([t]) => (isField ? !['block', 'info', 'image', 'button'].includes(t) : t === e.type) && (!column || !notColumns.includes(t))), e.type, {
    onchange: () => {
      e.type = kind.value;
      if (choosing.includes(e.type) && !e.catalog) e.options ||= make(d, e.type).options;
      if (!choosing.includes(e.type)) {
        delete e.options;
        delete e.catalog;
      }
      if (e.type === 'table') e.elements ||= make(d, 'table').elements;
      else delete e.elements;
      d.changed();
      d.redraw();
    },
  }); // prettier-ignore
  const options = () => {
    const c = area(optionsText(e.options), {
      rows: 6,
      onchange: () => {
        e.options = readOptions(c.value);
        d.changed();
      },
    });
    return labelled('Сонголтууд', c, optionsHint);
  };
  return [
    !column && h('h3', {}, types[e.type]),
    e.type === 'info' && b.words('Юу гэж', 'text', 'Утгыг хаалтад бичнэ: Нийт {SUM(owners.share)} хувь.', 4, again),
    !['info', 'image'].includes(e.type) && b.words('Нэр', 'label', '', 0, column ? undefined : again),
    e.type === 'image' && [b.words('Юун зураг вэ (харааны бэрхшээлтэй хүнд)', 'label'), picture(d, e, 'image')],
    idLine(e, column ? '' : 'element', d, column || undefined),
    isField && labelled('Төрөл', kind),
    !['info', 'button'].includes(e.type) && b.words('Тусламж', 'hint', 'Нэрийн доор жижгээр харагдана.'),
    choosing.includes(e.type) && [
      b.pick('Бэлэн жагсаалт', 'catalog', [['', 'Доор бичнэ'], ...d.known.catalogs.map((c) => [c.name, mn(c.title) || c.name])], '', again),
      !e.catalog && options(),
    ],
    isField && b.tick('Заавал бөглөнө', 'required'),
    !['info', 'image'].includes(e.type) && b.tick('Хагас өргөн', 'half', 'Хоёр нь нэг мөрөнд зэрэгцэнэ.'),
    b.when('Хэзээ харагдах'),
    e.type === 'button' && b.pick('Дарахад', 'action', actions),
    e.type === 'table' && columns(d, e),
    isField && [
      !column && registrations.length > 1 && b.many('Аль бүртгэлд хэрэгтэй (сонгоогүй бол бүгдэд)', 'registrations', registrations),
      rules(d, e),
      h(
        'details',
        {},
        h('summary', {}, 'Утга хаанаас ирэх'),
        b.formula('Томьёогоор тооцно', 'formula', 'Бичвэл хүн бөглөхгүй.'),
        b.formula('Анхны утга', 'default'),
        !own &&
          !column &&
          b.line(
            'Нэвтрэлтийн мэдээллээс',
            'claim',
            'Жишээ нь name, birthdate. Иргэн өөрчилж чадахгүй, порталд ирээгүй бол гараар ч бөглөхгүй. Өөрчилж болох бол анхны утганд applicant.email гэх мэтээр бичнэ.',
          ),
        !column && b.tick('Зөвхөн үйлдэл бөглөнө', 'readOnly'),
        !column && b.tick('QR кодоос уншуулж болно', 'scan'),
        !column && b.pick('Өөрчлөгдөхөд хийх үйлдэл', 'action', actions),
      ),
    ],
  ];
}

export function picture(d, o, key) {
  const file = h('input', {
    type: 'file',
    accept: 'image/png,image/jpeg',
    onchange: async () => {
      if (!file.files.length) return;
      o[key] = (await api('/v1/pictures', 'POST', { content: await base64(file.files[0]) })).id;
      d.changed();
      d.redraw();
    },
  });
  return [o[key] && h('img', { src: `/pictures/${o[key]}`, alt: '', className: 'thumb' }), labelled('Зургийн файл', file, 'PNG эсвэл JPEG, 2 МБ хүртэл.')];
}

function columns(d, e) {
  const box = h('fieldset', { className: 'pieces' });
  const list = e.elements;
  fill(
    box,
    h('legend', {}, 'Багана'),
    list.map((c, i) =>
      h(
        'details',
        { className: 'piece', open: c.id === d.column },
        h('summary', {}, `${mn(c.label) || c.id} · ${types[c.type]}`),
        elementPanel(d, c, false, { list, table: e.id }),
        h('div', { className: 'row' }, i > 0 && button('Дээш', () => (list.splice(i - 1, 0, ...list.splice(i, 1)), d.changed(), d.redraw())), button('Хасах', () => (list.splice(i, 1), d.changed(), d.redraw()), 'quiet danger')), // prettier-ignore
      ),
    ),
    button('Багана нэмэх', () => {
      let n = 1;
      while (list.some((c) => c.id === `column_${n}`)) n++;
      d.column = `column_${n}`;
      list.push({ id: d.column, type: 'text', label: { mn: 'Багана' } });
      d.changed();
      d.redraw();
    }),
  );
  return box;
}

function rules(d, e) {
  const r = { ...e.rules };
  const own = {
    ...d,
    changed: () => {
      if (Object.keys(r).length) e.rules = r;
      else delete e.rules;
      d.changed();
    },
    get s() {
      return d.s;
    },
  };
  const b = bind(r, own);
  const kind = {
    number: () => h('div', { className: 'pair' }, b.number('Хамгийн бага', 'min'), b.number('Хамгийн их', 'max')),
    date: () => [
      h('div', { className: 'pair' }, b.formula('Хамгийн эрт', 'earliest', 'Жишээ нь TODAY()'), b.formula('Хамгийн орой', 'latest')),
      h('div', { className: 'pair' }, b.number('Дор хаяж хэдэн жилийн өмнө', 'olderThan', '18 бол насанд хүрсэн.', { min: 0, step: 1 }), b.number('Хэдэн жилээс дотогш', 'youngerThan', '', { min: 0, step: 1 })), // prettier-ignore
    ],
  };
  const text = () => [
    h('div', { className: 'pair' }, b.number('Хамгийн цөөн тэмдэгт', 'minLength', '', { min: 0, step: 1 }), b.number('Хамгийн олон', 'maxLength', '', { min: 0, step: 1 })), // prettier-ignore
    b.line('Хэлбэр', 'mask', '9 нь цифр, A нь үсэг, * нь аль нь ч: 9999-9999'),
    b.line('Агуулсан байх', 'contains'),
    b.line('Regular expression', 'pattern'),
  ];
  return h(
    'details',
    { open: Object.keys(r).length > 0 },
    h('summary', {}, 'Шалгах дүрэм'),
    ['text', 'paragraph', 'email', 'phone'].includes(e.type) ? text() : kind[e.type]?.(),
    b.formula('Биелэх ёстой томьёо', 'formula', 'Жишээ нь SUM(owners.share) = 100. Өөрийн утгыг value гэнэ.'),
    b.words('Зөрчвөл хэлэх', 'message'),
  );
}

export function formView(view, d) {
  const s = d.s;
  // The part is an element, or a screen when nothing in it is chosen.
  let screen =
    s.screens.find((c) => c.id === d.part || find((c.elements ||= []), d.part)) ||
    s.screens.find((c) => c.id === d.screen) ||
    s.screens.find((c) => c.kind === 'form') ||
    s.screens[0];
  if (!screen) {
    screen = { id: 'form', kind: 'form', name: screenNames.form, elements: [] };
    s.screens.push(screen);
    d.changed();
  }
  d.screen = screen.id;
  const elements = (screen.elements ||= []);
  const chosen = find(elements, d.part) ? d.part : '';
  const pick = (id) => {
    d.part = id || screen.id;
    d.redraw();
  };
  const built = builder(d, elements, { at: () => chosen, pick });
  const more = Object.entries(kinds).filter(([k]) => k === 'form' || !s.screens.some((c) => c.kind === k));
  const add = select([['', 'Дэлгэц нэмэх…'], ...more], '', {
    'aria-label': 'Дэлгэц нэмэх',
    onchange: () => {
      const id = s.screens.some((c) => c.id === add.value) ? freshID(s, 'screen') : add.value;
      s.screens.push({ id, kind: add.value, name: { ...screenNames[add.value] }, elements: [] });
      const order = Object.keys(kinds);
      s.screens.sort((a, b) => order.indexOf(a.kind) - order.indexOf(b.kind));
      d.changed();
      d.part = id;
      d.redraw();
    },
  });

  const canvas = h('div', { className: 'sheet' });
  if (d.preview) preview(canvas, d, screen);
  else fill(canvas, built.canvas);
  fill(
    view,
    h(
      'div',
      { className: 'row screens' },
      s.screens.map((c) =>
        h(
          'button',
          {
            type: 'button',
            className: `chip ${c.off ? 'off' : ''} ${d.wrong(c.id) ? 'wrong' : ''}`,
            'aria-current': c === screen ? 'true' : null,
            onclick: () => ((d.part = c.id), d.redraw()),
          },
          mn(c.name) || c.id,
        ),
      ),
      add,
      button(d.preview ? 'Засах руу буцах' : 'Урьдчилан харах', () => {
        d.preview = !d.preview;
        d.redraw();
      }, 'outline'), // prettier-ignore
    ),
    h(
      'div',
      { className: 'designer' },
      d.preview ? h('div', {}) : built.palette,
      canvas,
      h('div', { className: 'panel' }, built.panel || screenPanel(d, screen)),
    ),
  );
}

function screenPanel(d, c) {
  const b = bind(c, d);
  const s = d.s;
  const same = s.screens.filter((x) => x.kind === c.kind);
  const i = s.screens.indexOf(c);
  const says = {
    guide: 'Энэ дэлгэц аль бүртгэл хамаатайг, бүрдүүлэх баримт, хураамжийг өөрөө харуулна. Чиглүүлэх асуултуудаа энд нэмнэ.',
    documents: 'Файлаар өгөх баримтуудыг өөрөө жагсаана.',
    payment: 'Хураамжийг өөрөө тооцож, төлүүлнэ.',
    send: 'Дутуу зүйлийг өөрөө хэлж, илгээхийг зөвшөөрүүлнэ.',
  };
  return [
    h('h3', {}, `Дэлгэц: ${kinds[c.kind]}`),
    says[c.kind] && h('p', { className: 'hint' }, says[c.kind]),
    b.words('Нэр', 'name', '', 0, () => d.soon()),
    idLine(c, 'screen', d),
    b.when('Хэзээ харагдах'),
    b.tick('Унтраасан', 'off', 'Иргэнд харагдахгүй.'),
    h(
      'div',
      { className: 'row' },
      same.indexOf(c) > 0 && button('Урагш', () => (s.screens.splice(i - 1, 0, ...s.screens.splice(i, 1)), d.changed(), d.redraw())), // prettier-ignore
      same.indexOf(c) < same.length - 1 && button('Хойш', () => (s.screens.splice(i + 1, 0, ...s.screens.splice(i, 1)), d.changed(), d.redraw())), // prettier-ignore
      s.screens.length > 1 && button('Дэлгэцийг устгах', () => (s.screens.splice(i, 1), (d.part = ''), d.changed(), d.redraw()), 'quiet danger'), // prettier-ignore
    ),
    h('p', { className: 'hint' }, 'Элементийг зүүн талаас чирж тавина, эсвэл дарж нэмнэ. Гараар: сонгоод Alt + дээш, доош.'),
  ];
}

// preview fills in a screen as it is now, without saving anything.
async function preview(box, d, screen) {
  d.tried ||= { values: {}, claims: { name: 'Туршилт Иргэн', email: 'turshilt@example.mn' } };
  const ask = () => api(`/v1/preview?lang=${d.lang || 'mn'}`, 'POST', { service: d.s, ...d.tried });
  let out;
  try {
    out = await ask();
  } catch (e) {
    fill(box, h('p', { className: 'failed' }, e.message));
    return;
  }
  const mine = out.form.screens.find((c) => c.id === screen.id);
  const f = fields(mine?.elements || [], {
    lang: d.lang || 'mn',
    on: {
      async change(id, value) {
        d.tried.values[id] = value;
        out = await ask();
        f.update(out);
        list();
      },
      act: () => say('Үйлдлийг Турших хэсэгт хийж үзнэ.'),
    },
  });
  const faults = h('div', {});
  const list = () => {
    const all = out.state.faults.filter((x) => x.screen === screen.id);
    fill(
      faults,
      all.length > 0 && [
        h('h4', {}, 'Иргэнд хэлэх зүйл'),
        h(
          'ul',
          { className: 'hint' },
          all.map((x) => h('li', {}, x.message)),
        ),
      ],
    );
  };
  const lang = select(d.s.languages.map((l) => [l, l]), d.lang || 'mn', { 'aria-label': 'Хэл', onchange: () => ((d.lang = lang.value), d.redraw()) }); // prettier-ignore
  const claims = area(pairsText(Object.entries(d.tried.claims).map(([name, value]) => ({ name, value }))), {
    rows: 2,
    onchange: () => {
      d.tried.claims = Object.fromEntries(readPairs(claims.value).map((p) => [p.name, p.value]));
      d.redraw();
    },
  });
  fill(
    box,
    h('div', { className: 'row' }, d.s.languages.length > 1 && lang, button('Хоослох', () => ((d.tried.values = {}), d.redraw()))), // prettier-ignore
    out.state.screens.includes(screen.id) ? h('h2', {}, mn(screen.name)) : h('p', { className: 'hint' }, 'Энэ дэлгэц одоогийн хариултаар харагдахгүй.'),
    f.el,
    faults,
    h('details', {}, h('summary', {}, 'Нэвтэрсэн хүний мэдээлэл'), labelled('Утга', claims, 'Мөр бүрд нэр = утга.')),
  );
  f.update(out);
  list();
}
