// Editing one part of a service: controls that write into the definition, the
// editor of conditions, and ids that change everywhere at once.
import { area, button, check, fill, h, inLang, input, labelled, many, newID, select } from './ui.js';

export const mn = (text) => inLang(text, 'mn');
const languageNames = { mn: 'монгол', en: 'англи', ru: 'орос', zh: 'хятад', kk: 'казах' };

const has = (v) => !(v === '' || v === undefined || v === null || v === false || (Array.isArray(v) && !v.length));

// bind makes controls for the properties of o. What is empty is left out of
// the definition. d is the designer: d.s the service, d.changed() after each
// change.
export function bind(o, d) {
  const put = (key, v, then) => {
    if (has(v)) o[key] = v;
    else delete o[key];
    d.changed();
    then?.(v);
  };
  const line = (label, key, hint, more = {}, then) => {
    const c = input(o[key] ?? '', { ...more, onchange: () => put(key, c.value.trim(), then) });
    return labelled(label, c, hint);
  };
  return {
    put,
    line,
    text: (label, key, hint, rows = 4) => {
      const c = area(o[key] ?? '', { rows, onchange: () => put(key, c.value.trim()) });
      return labelled(label, c, hint);
    },
    number: (label, key, hint, more = {}) => {
      const c = h('input', { type: 'number', step: 'any', value: o[key] ?? '', ...more, onchange: () => put(key, c.value === '' ? '' : Number(c.value)) });
      return labelled(label, c, hint);
    },
    tick: (label, key, hint, then) => {
      const c = check(o[key], { onchange: () => put(key, c.checked, then) });
      return labelled(label, c, hint);
    },
    pick: (label, key, options, hint, then) => {
      const known = !has(o[key]) || options.some(([v]) => v === o[key]);
      const c = select(known ? options : [...options, [o[key], `${o[key]} (алга болсон)`]], o[key] ?? '', { onchange: () => put(key, c.value, then) });
      return labelled(label, c, hint);
    },
    many: (label, key, options, then) => {
      const now = o[key] || [];
      const lost = now.filter((v) => !options.some(([x]) => x === v)).map((v) => [v, `${v} (алга болсон)`]);
      const m = many(label, [...options, ...lost], now);
      m.el.addEventListener('change', () => put(key, m.value(), then));
      return m.el;
    },
    formula: (label, key, hint, more = {}) => line(label, key, hint, { className: 'formula', list: formulaList(d), spellcheck: false, ...more }),
    // words is a text in each language of the service.
    words: (label, key, hint, rows = 0, then) => {
      const languages = d.s.languages;
      const read = (l) => (typeof o[key] === 'string' ? o[key] : (o[key]?.[l] ?? o[key]?.[''] ?? ''));
      const inputs = languages.map((l) => {
        const c = (rows ? area : input)(read(l), {
          ...(rows && { rows, spellcheck: true, className: 'plain' }),
          onchange: () => {
            const all = Object.fromEntries(inputs.map(([x, i]) => [x, i.value.trim()]).filter(([, v]) => v));
            put(key, Object.keys(all).length ? all : '', then);
          },
        });
        return [l, c];
      });
      const all = inputs.map(([l, c]) => labelled(languages.length > 1 ? `${label} (${languageNames[l] || l})` : label, c));
      return [languages.length > 1 ? h('div', { className: 'pair' }, all) : all, hint && h('p', { className: 'hint under' }, hint)];
    },
    when: (label, key = 'when', none = 'Үргэлж') => conditionEditor(label, o, key, d, none),
  };
}

// everyField is every field there is, with those inside blocks. Columns of
// tables come as owners.share.
export function everyField(s) {
  const out = [];
  const look = (all, above) =>
    all?.forEach((e) => {
      if (e.type === 'block') look(e.elements, above);
      else if (!['info', 'image', 'button'].includes(e.type)) {
        out.push({ id: above + e.id, e, label: mn(e.label) || e.id });
        if (e.type === 'table') look(e.elements, `${above}${e.id}.`);
      }
    });
  s.screens.forEach((c) => look(c.elements, ''));
  s.roles.forEach((r) => look(r.elements, ''));
  return out;
}

const functions = 'IF SUM MIN MAX AVG MEDIAN COUNT CEILING FLOOR ROUND CONCAT CONCAT_WS LEN REPLACE UPPER_CASE LOWER_CASE CONTAINS EMPTY TODAY YEAR AGE'.split(
  ' ',
);

// formulaList offers fields and functions while a formula is typed.
function formulaList(d) {
  const id = 'formula-words';
  const old = document.getElementById(id);
  const list = h('datalist', { id }, everyField(d.s).map((f) => h('option', { value: f.id }, f.label)), functions.map((f) => h('option', { value: `${f}(` }))); // prettier-ignore
  if (old) old.replaceWith(list);
  else document.body.append(list);
  return id;
}

export const connections = (d) => [['', 'Сонгоно уу'], ...d.known.connections.map((c) => [c.name, c.name])];

const operators = { '=': 'тэнцүү', '!=': 'тэнцүү биш', '<': 'бага', '<=': 'ихгүй', '>': 'их', '>=': 'багагүй', contains: 'агуулсан', empty: 'хоосон', filled: 'бөглөсөн' }; // prettier-ignore
const kinds = { field: 'Талбарын утгаар', determinant: 'Нэрлэсэн нөхцөлөөр', formula: 'Томьёогоор', all: 'Бүгд биелэхэд', any: 'Аль нэг нь биелэхэд', not: 'Биелээгүй үед' }; // prettier-ignore
const kindOf = (w) => (w ? Object.keys(kinds).find((k) => k in w) || 'field' : '');
const blankOf = (kind, d) =>
  ({
    '': undefined,
    field: { field: everyField(d.s)[0]?.id || '', op: '=', value: '' },
    determinant: { determinant: d.s.determinants?.[0]?.id || '' },
    formula: { formula: '' },
    all: { all: [] },
    any: { any: [] },
    not: { not: { field: everyField(d.s)[0]?.id || '', op: '=', value: '' } },
  })[kind];

function conditionEditor(label, o, key, d, none) {
  const box = h('fieldset', { className: 'condition' });
  const draw = () =>
    fill(
      box,
      h('legend', {}, label),
      condition(o[key], (w) => (w ? (o[key] = w) : delete o[key]), draw, d, none),
    );
  draw();
  return box;
}

// condition edits w; put() puts another in its place.
function condition(w, put, redraw, d, none) {
  const kind = kindOf(w);
  const which = select([...(none ? [['', none]] : []), ...Object.entries(kinds)], kind, {
    'aria-label': 'Нөхцөлийн төрөл',
    onchange: () => {
      put(blankOf(which.value, d));
      d.changed();
      redraw();
    },
  });
  const parts = [which];
  if (kind === 'field') parts.push(comparison(w, redraw, d));
  if (kind === 'determinant') {
    const c = select([['', 'Сонгоно уу'], ...(d.s.determinants || []).map((x) => [x.id, mn(x.name) || x.id])], w.determinant, {
      'aria-label': 'Нөхцөл',
      onchange: () => {
        w.determinant = c.value;
        d.changed();
      },
    });
    parts.push(c);
  }
  if (kind === 'formula') {
    const c = input(w.formula, {
      className: 'formula',
      'aria-label': 'Томьёо',
      list: formulaList(d),
      onchange: () => {
        w.formula = c.value.trim();
        d.changed();
      },
    });
    parts.push(c);
  }
  if (kind === 'not')
    parts.push(
      h(
        'div',
        { className: 'inside' },
        condition(w.not, (x) => (w.not = x), redraw, d),
      ),
    );
  if (kind === 'all' || kind === 'any') {
    const list = w[kind];
    const add = (one) => {
      list.push(one);
      d.changed();
      redraw();
    };
    parts.push(
      h(
        'div',
        { className: 'inside' },
        list.map((x, i) =>
          h(
            'div',
            { className: 'one' },
            condition(x, (y) => (list[i] = y), redraw, d),
            button('Хасах', () => {
              list.splice(i, 1);
              d.changed();
              redraw();
            }),
          ),
        ),
        button('Нөхцөл нэмэх', () => add(blankOf('field', d))),
      ),
    );
  }
  return parts;
}

function comparison(w, redraw, d) {
  const all = everyField(d.s);
  const field = select([...(all.some((f) => f.id === w.field) ? [] : [[w.field, w.field || 'Сонгоно уу']]), ...all.map((f) => [f.id, f.label])], w.field, {
    'aria-label': 'Талбар',
    onchange: () => {
      w.field = field.value;
      delete w.value;
      d.changed();
      redraw();
    },
  });
  const op = select(Object.entries(operators), w.op, {
    'aria-label': 'Харьцуулалт',
    onchange: () => {
      w.op = op.value;
      if (['empty', 'filled'].includes(w.op)) delete w.value;
      d.changed();
      redraw();
    },
  });
  const put = (v) => {
    w.value = v;
    d.changed();
  };
  const e = all.find((f) => f.id === w.field)?.e;
  const name = { 'aria-label': 'Утга' };
  let value = null;
  const catalog = d.known.catalogs.find((c) => c.name === e?.catalog);
  if (['empty', 'filled'].includes(w.op)) value = null;
  else if (e?.type === 'checkbox')
    value = select([['true', 'Тийм'], ['false', 'Үгүй']], String(w.value ?? ''), { ...name, onchange: () => put(value.value === 'true') }); // prettier-ignore
  else if (e?.options || catalog)
    value = select([['', 'Сонгоно уу'], ...(catalog || e).options.map((o) => [o.value, mn(o.label)])], w.value ?? '', { ...name, onchange: () => put(value.value) }); // prettier-ignore
  else {
    value = input(w.value ?? '', {
      ...name,
      type: { number: 'number', date: 'date' }[e?.type] || 'text',
      step: 'any',
      onchange: () => put(e?.type === 'number' && value.value !== '' ? Number(value.value) : value.value),
    });
  }
  return h('div', { className: 'compare' }, field, op, value);
}

// ---- Ids ----

// used are the ids of one kind.
export function used(s) {
  const out = new Set();
  const look = (all) => all?.forEach((e) => (out.add(e.id), look(e.elements || e.items)));
  for (const key of ['registrations', 'determinants', 'documents', 'templates', 'actions', 'screens', 'roles']) look(s[key]);
  s.registrations.forEach((r) => look(r.fees));
  s.roles.forEach((r) => look(r.elements));
  return out;
}

export function freshID(s, prefix) {
  const taken = used(s);
  for (let n = 1; ; n++) if (!taken.has(`${prefix}_${n}`)) return `${prefix}_${n}`;
}

const formulaKeys = ['formula', 'default', 'earliest', 'latest', 'value', 'ok', 'field'];
const textKeys = ['text', 'fail', 'path', 'number', 'query', 'mn', 'en', ''];

// rename gives something another id, wherever the service names it.
export function rename(s, kind, from, to) {
  const word = new RegExp(`("(?:[^"\\\\]|\\\\.)*")|(?<![\\w.])${from}(?!\\w)`, 'g');
  const formula = (t) => t.replace(word, (all, quoted) => quoted || to);
  const holes = (t) => t.replace(/\{([^{}]*)\}/g, (_, f) => `{${formula(f)}}`);
  const walk = (o, key, above) => {
    if (Array.isArray(o)) {
      return o.map((x) => {
        const list = { registration: ['registrations'], document: ['gives'], role: ['to', 'start'] }[kind];
        return typeof x === 'string' ? (list?.includes(key) && x === from ? to : x) : walk(x, key, above);
      });
    }
    if (!o || typeof o !== 'object') return o;
    for (const [k, v] of Object.entries(o)) {
      if (typeof v !== 'string') o[k] = walk(v, k, key);
      else if (kind === 'element') {
        if (key === 'save' && k === 'name' && v === from) o[k] = to;
        else if (k === 'value' && (key === 'options' || o.op)) continue;
        else if (formulaKeys.includes(k)) o[k] = formula(v);
        else if (textKeys.includes(k) || !['id', 'name', 'type', 'op'].includes(k)) o[k] = holes(v);
      } else if (
        v === from &&
        { document: ['document'], template: ['template'], action: ['action'], determinant: ['determinant'], role: ['before'], screen: ['to'] }[kind]?.includes(
          k,
        )
      )
        o[k] = to;
    }
    return o;
  };
  walk(s, '', '');
}

// idLine edits an id. It is changed wherever it is used. A column has its
// table's id before its own.
export function idLine(o, kind, d, column) {
  const c = input(o.id, {
    pattern: '[A-Za-z_][A-Za-z0-9_]{0,99}',
    required: true,
    onchange: () => {
      const to = c.value.trim();
      const taken = column ? column.list.some((x) => x !== o && x.id === to) : used(d.s).has(to);
      if (to === o.id) return;
      if (!c.checkValidity() || taken) {
        c.value = o.id;
        throw new Error(taken ? `${to} гэсэн код байна.` : 'Код нь латин үсэг, тоо, доогуур зураас.');
      }
      if (column) rename(d.s, 'element', `${column.table}.${o.id}`, `${column.table}.${to}`);
      else if (kind) rename(d.s, kind, o.id, to);
      for (const at of ['part', 'item', 'element', 'column', 'screen']) if (d[at] === o.id) d[at] = to;
      o.id = to;
      d.changed();
      d.soon();
    },
  });
  return labelled('Код', c, 'Томьёо, өгөгдөлд ингэж нэрлэнэ. Солиход хэрэглэсэн газар бүрд солигдоно.');
}

export const move = (list, i, by) => {
  const to = i + by;
  if (to < 0 || to >= list.length) return false;
  list.splice(to, 0, ...list.splice(i, 1));
  return true;
};

// pieces edits a list inside a part: each is a box, which can be moved and
// taken away.
export function pieces(title, o, key, d, { make, add = 'Нэмэх', each, hint }) {
  const box = h('fieldset', { className: 'pieces' });
  const id = newID();
  const draw = () => {
    const list = o[key] || [];
    const after = () => {
      if (!list.length) delete o[key];
      d.changed();
      draw();
    };
    fill(
      box,
      h('legend', { id }, title),
      hint && h('p', { className: 'hint' }, hint),
      list.map((x, i) =>
        h(
          'div',
          { className: 'piece' },
          each(x, draw),
          h(
            'div',
            { className: 'row' },
            i > 0 && button('Дээш', () => (move(list, i, -1), after())),
            i < list.length - 1 && button('Доош', () => (move(list, i, 1), after())),
            button('Хасах', () => (list.splice(i, 1), after()), 'quiet danger'),
          ),
        ),
      ),
      make &&
        button(add, () => {
          const one = make();
          if (!one) return;
          o[key] = [...list, one];
          d.changed();
          draw();
        }),
    );
  };
  draw();
  return box;
}

// chooser is a list with the chosen one's panel beside it.
export function chooser(d, view, { list, name, add, panel, empty, extra }) {
  const at = d.part;
  const chosen = list().find((x) => x.id === at) || list()[0];
  const pick = (id) => {
    d.part = id;
    d.redraw();
  };
  const i = list().indexOf(chosen);
  const after = () => {
    d.changed();
    d.redraw();
  };
  fill(
    view,
    extra,
    h(
      'div',
      { className: 'chooser' },
      h(
        'div',
        {},
        h('ul', { className: 'names' }, list().map((x) => h('li', {}, h('button', { type: 'button', className: d.wrong(x.id) ? 'wrong' : '', 'aria-current': x === chosen ? 'true' : null, onclick: () => pick(x.id) }, name(x))))), // prettier-ignore
        add.map(([text, make]) =>
          button(text, () => {
            const one = make();
            list().push(one);
            d.part = one.id;
            after();
          }),
        ),
      ),
      chosen
        ? h(
            'div',
            { className: 'panel' },
            panel(chosen),
            h(
              'div',
              { className: 'row' },
              i > 0 && button('Дээш', () => (move(list(), i, -1), after())),
              i < list().length - 1 && button('Доош', () => (move(list(), i, 1), after())),
              button('Устгах', () => (list().splice(i, 1), after()), 'quiet danger'),
            ),
          )
        : h('p', { className: 'hint' }, empty),
    ),
  );
}
