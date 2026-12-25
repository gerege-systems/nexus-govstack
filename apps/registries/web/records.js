// The records of a registry: search, and one record with its history.
import {
  api,
  area,
  base64,
  button,
  check,
  dialog,
  guard,
  h,
  inOrder,
  input,
  labelled,
  many,
  parsed,
  picture,
  save,
  say,
  select,
  sure,
  table,
  cells,
  when,
} from './ui.js';

const shown = (f, v) => {
  if (v === undefined || v === null) return '';
  if (typeof v === 'boolean') return v ? 'тийм' : 'үгүй';
  if (f?.format === 'file') return v.originalName;
  if (f?.format === 'geo-point') return `${v.lat}, ${v.lon}`;
  const label = f?.catalog?.find((c) => c.value === v)?.label;
  return label || (typeof v === 'object' ? JSON.stringify(v) : String(v));
};

const pictures = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'];

// linked are the fields of a schema that hold another registry's value, by the
// names that the block has for them, with what a record has there.
function linked(group, record = {}, before = '') {
  return inOrder(group.properties).flatMap(([name, f]) => {
    if (isGroup(f)) return linked(f, record?.[name], `${before}${name}/`);
    if (!f.link) return [];
    return [{ name: before + name, title: f.title || name, link: f.link, many: f.type === 'array', values: [record?.[name] ?? []].flat() }];
  });
}

const at = (record, name) => name.split('/').reduce((v, part) => v?.[part], record);

const isGroup = (f) => f.type === 'object' && !f.format;

// control is the input for a field; value() is undefined when it was left as it
// is.
function control(base, f, was) {
  const text = was === undefined || was === null ? '' : String(was);
  const plain = (el, read = (v) => v) => ({ el, value: () => (el.value === text ? undefined : el.value === '' ? null : read(el.value)) });
  const number = (v) => {
    if (Number.isNaN(Number(v))) throw new Error(`${v}: тоо биш байна.`);
    return Number(v);
  };
  const choices = f.catalog || f.enum?.map((v) => ({ value: v, label: v }));
  if (choices) return plain(select([['', ''], ...choices.map((c) => [c.value, c.label || c.value])], text));
  if (f.type === 'boolean')
    return plain(
      select(
        [
          ['', ''],
          ['true', 'тийм'],
          ['false', 'үгүй'],
        ],
        text,
      ),
      (v) => v === 'true',
    );
  if (f.format === 'file') {
    const el = h('input', { type: 'file', accept: (f.accept || []).join(',') });
    return {
      el,
      value: async () => {
        const file = el.files[0];
        if (!file) return undefined;
        const kept = await api(`${base}/files`, 'POST', { name: file.name, type: file.type || 'application/octet-stream', content: await base64(file) });
        return { $documentId: kept.$documentId };
      },
    };
  }
  if (f.type === 'array' || f.type === 'object') {
    const json = was === undefined ? '' : JSON.stringify(was, null, 2);
    const el = area(json, { rows: 3 });
    return { el, value: () => (el.value === json ? undefined : el.value.trim() === '' ? null : parsed(el.value, 'Утга')) };
  }
  if (f.type === 'number' || f.type === 'integer') return plain(input(text, { inputMode: 'decimal' }), number);
  if (f.format === 'date') return plain(input(text, { type: 'date' }));
  if (f.format === 'time') return plain(input(text, { type: 'time', step: 1 }));
  if (f.format === 'date-time') return plain(input(text, { placeholder: '2026-12-31T23:59:00Z' }));
  return plain(f.maxLength > 200 ? area(text) : input(text, { type: f.format === 'email' ? 'email' : 'text' }));
}

function form(base, group, record = {}) {
  const parts = inOrder(group.properties).map(([name, f]) => {
    if (isGroup(f)) {
      const inner = form(base, f, record[name] || {});
      return [name, inner.value, h('fieldset', {}, h('legend', {}, f.title || name), inner.el)];
    }
    if (f.readOnly)
      return [name, () => undefined, record[name] === undefined ? null : h('p', {}, h('strong', {}, f.title || name), ` ${shown(f, record[name])}`)];
    const c = control(base, f, record[name]);
    const hint = [
      f.description,
      f.example !== undefined && `Жишээ: ${f.example}`,
      f.secret && 'Нууц: утга нь энд харагдахгүй, бичвэл солигдоно.',
      f.format === 'file' && record[name] && `Одоо: ${record[name].originalName}`,
    ]
      .filter(Boolean)
      .join(' ');
    return [name, c.value, labelled((f.title || name) + (group.required?.includes(name) ? ' *' : ''), c.el, hint)];
  });
  return {
    el: h(
      'div',
      {},
      parts.map(([, , el]) => el),
    ),
    value: async () => {
      const out = {};
      for (const [name, value] of parts) {
        const v = await value();
        if (v !== undefined) out[name] = v;
      }
      return Object.keys(out).length ? out : undefined;
    },
  };
}

// of is one value of a field, when the view was opened from a record linked to it.
export async function recordsView(view, d, go, of) {
  if (!d.versions.length) {
    view.replaceChildren(h('p', { className: 'hint' }, 'Нийтэлсний дараа энд бичлэгүүд харагдана.'));
    return;
  }
  const base = `/data/${d.code}/${d.versions[0].version}`;
  const manage = `/v1/databases/${d.code}`;
  const schema = await api(`${base}/schema`);
  const single = inOrder(schema.properties).filter(([, f]) => ['string', 'number', 'integer', 'boolean'].includes(f.type) && f.format !== 'file' && !f.secret);
  const columns = single.slice(0, 7);
  const searchable = single.map(([n, f]) => [n, f.title || n]);

  let page = 1;
  const search = input('', { type: 'search' });
  const filter = select([['', 'Бүх талбараас'], ...searchable], '');
  const order = select([['', 'Оруулсан дарааллаар'], ...searchable], '');
  const down = check(false);
  const archived = check(false);
  const inPlace = check(false, { onchange: () => load(page) });
  const list = h('div', {});
  let ticked = new Map();
  const drop = h('span', {});
  const count = () =>
    drop.replaceChildren(
      ticked.size
        ? sure(`Сонгосон ${ticked.size}-г устгах`, async () => {
            await api(`${base}/deleteEntries`, 'POST', { records: [...ticked.keys()] });
            await load(page);
          })
        : '',
    );
  const tick = (r) =>
    check(ticked.has(r.$recordId), {
      'aria-label': 'Сонгох',
      onchange: (event) => {
        if (event.target.checked) ticked.set(r.$recordId, r);
        else ticked.delete(r.$recordId);
        count();
      },
    });
  const query = () => {
    const q = new URLSearchParams();
    // Of one field the block compares the whole value with a pattern: here it is a
    // text somewhere in it.
    if (search.value) q.set('search', filter.value ? `.*${search.value.replace(/[\\^$.*+?()[\]{}|]/g, '\\$&')}.*` : search.value);
    if (filter.value) q.set('filter', filter.value);
    if (order.value) q.set('orderBy', order.value);
    if (down.checked) q.set('ordering', 'descending');
    if (archived.checked) q.set('archived', 'true');
    if (of) q.set(`query.${of.field}`, of.value);
    return q;
  };

  async function load(to = 1) {
    page = to;
    const q = query();
    q.set('page', page);
    q.set('pageSize', 50);
    const found = await api(`${base}?${q}`);
    say('');
    ticked = new Map(); // only what is on the page is deleted
    count();
    const several = d.state !== 'archived' && !archived.checked;
    list.replaceChildren(
      h('p', { className: 'hint' }, `${found.count} бичлэг`),
      table(
        [...(several ? [''] : []), ...columns.map(([n, f]) => f.title || n)],
        found.results.map((r) =>
          cells(
            ...(several ? [tick(r)] : []),
            ...columns.map(([n, f], i) => {
              if (i === 0) return button(shown(f, r[n]) || '(хоосон)', () => detail(r), 'link');
              if (inPlace.checked && !f.readOnly) return cell(n, f, r);
              return f.link && r[n] !== undefined ? button(shown(f, r[n]), () => follow(f.link, r[n]), 'link') : shown(f, r[n]);
            }),
          ),
        ),
        'Бичлэгүүд',
      ),
      h('div', { className: 'row' }, found.previous && button('Өмнөх', () => load(page - 1)), found.next && button('Дараах', () => load(page + 1))),
    );
  }

  const follow = (link, value) => go.records(link.database, { field: link.field, value });

  // cell is a value that is changed where it stands.
  function cell(n, f, r) {
    const box = h('div', {});
    const draw = () => {
      const c = control(base, f, r[n]);
      c.el.setAttribute('aria-label', f.title || n);
      c.el.addEventListener(
        'change',
        guard(async () => {
          const v = await c.value();
          if (v === undefined) return;
          await api(`${base}/update`, 'PUT', { query: { content: { $recordId: r.$recordId } }, write: { content: { [n]: v } } });
          if (v === null) delete r[n];
          else r[n] = v;
          draw();
          say('Хадгаллаа.');
        }),
      );
      box.replaceChildren(c.el);
    };
    draw();
    return box;
  }

  // pointing are the records of other registries that hold a value of this one.
  async function pointing(record) {
    const { databases } = await api('/databases');
    return databases
      .filter((x) => !x.isDraft)
      .flatMap((x) =>
        linked(x.schema)
          .filter((l) => !l.many && l.link.database.toLowerCase() === d.code.toLowerCase() && at(record, l.link.field) !== undefined)
          .map((l) => button(`${x.name}: ${l.title}`, () => go.records(x.code, { field: l.name, value: at(record, l.link.field) }), 'link')),
      );
  }

  function add() {
    const f = form(base, schema);
    dialog('Шинэ бичлэг', f.el, async () => {
      await api(`${base}/create`, 'POST', { write: { content: (await f.value()) || {} } });
      await load(page);
    });
  }

  function detail(record) {
    const id = record.$recordId;
    const f = form(base, schema, record);
    const history = h('div', {});
    const around = h('div', {});
    const leave = (el) => (el.addEventListener('click', () => box.close()), el);
    const related = h(
      'div',
      { className: 'row' },
      linked(schema, record).flatMap((l) => l.values.map((v) => leave(button(`${l.title}: ${v}`, () => follow(l.link, v), 'link')))),
      button('Харилцаа', async () => around.replaceChildren(...(await relations(id, leave)))),
      button('Энэ бичлэгтэй холбогдсон нь', async (event) => {
        const found = await pointing(record);
        event.target.replaceWith(...(found.length ? found.map(leave) : ['Холбогдсон бүртгэл алга.']));
      }),
    );
    const files = inOrder(schema.properties).filter(([n, x]) => x.format === 'file' && record[n]);
    const act = (path, method) => async () => {
      await api(path, method);
      box.close();
      await load(page);
    };
    const box = dialog(
      'Бичлэг',
      [
        f.el,
        files.map(([n]) => [
          pictures.includes(record[n].type) && button(`Нээх: ${record[n].originalName}`, () => picture(record[n].url, record[n].originalName)),
          button(`Татах: ${record[n].originalName}`, () => save(record[n].url, record[n].originalName)),
        ]),
        related,
        around,
        h(
          'div',
          { className: 'row' },
          button('Түүх, хэн үзсэн', async () => history.replaceChildren(await historyOf(manage, id))),
          d.sharing && button('Холбоосоор үзүүлэх', () => share(id)),
          archived.checked
            ? button('Архиваас гаргах', act(`${base}/${id}/archive?undo=true`, 'POST'))
            : button('Архивлах', act(`${base}/${id}/archive`, 'POST')),
          sure('Устгах', act(`${base}/${id}/delete`, 'DELETE')),
          sure('Ул мөргүй арилгах', act(`${manage}/records/${id}/erase`, 'POST')),
        ),
        history,
      ],
      async () => {
        const change = await f.value();
        if (change) await api(`${base}/update`, 'PUT', { query: { content: { $recordId: id } }, write: { content: change } });
        await load(page);
      },
    );
  }

  // relations are the lines from a record, and what is said of each.
  async function relations(id, leave) {
    const { lines, more } = await api(`${base}/${id}/related`);
    const end = (e) => (e.record === id ? String(e.value) : leave(button(String(e.value), () => follow(e, e.value), 'link')));
    return [
      table(
        ['Харилцаа', 'Хэнээс', 'Хэн рүү', 'Тайлбар'],
        lines.map((l) => {
          const rest = Object.entries(l.content).filter(([k, v]) => k !== '$recordId' && v !== l.from.value && v !== l.to.value);
          return cells(l.database, end(l.from), end(l.to), rest.map(([k, v]) => `${k}: ${shown(null, v)}`).join(', '));
        }),
        'Харилцаа',
      ),
      more ? h('p', { className: 'hint' }, 'Эхний 500-г харуулав.') : '',
    ];
  }

  async function share(id) {
    const { Resources: groups } = await api('/scim/v2/Groups?count=200');
    const openers = many(
      'Зөвхөн эдгээр бүлэг нээнэ',
      groups.map((g) => [`group:${g.id}`, g.displayName]),
      [],
    );
    const agreement = input('');
    const consent = input('');
    const hours = select(
      [
        ['24', '1 өдөр'],
        ['168', '7 өдөр'],
        ['720', '30 өдөр'],
      ],
      '24',
    );
    const note = input('', { maxLength: 500 });
    const boxes = inOrder(schema.properties)
      .filter(([, f]) => !f.secret)
      .map(([n, f]) => [n, check(false), f.title || n]);
    dialog(
      'Холбоосоор үзүүлэх',
      [
        h('p', { className: 'hint' }, 'Доор хязгаарлахгүй бол холбоостой хэн ч сонгосон талбаруудыг харна.'),
        boxes.map(([, box, text]) => labelled(text, box)),
        labelled('Хугацаа', hours),
        labelled('Тэмдэглэл', note),
        h(
          'details',
          {},
          h('summary', {}, 'Хэн, ямар үед нээх'),
          groups.length ? openers.el : '',
          labelled('Consent блокийн гэрээний дугаар', agreement),
          labelled('Зөвшөөрлийн дугаар', consent, 'Зөвшөөрлөө цуцалмагц холбоос ажиллахгүй болно.'),
        ),
      ],
      async () => {
        const made = await api(`${manage}/shares`, 'POST', {
          record: id,
          fields: boxes.filter(([, b]) => b.checked).map(([n]) => n),
          hours: Number(hours.value),
          note: note.value,
          openers: openers.value().length ? openers.value() : undefined,
          agreement: agreement.value.trim() || undefined,
          consent: consent.value.trim() || undefined,
        });
        const code = document.importNode(new DOMParser().parseFromString(made.qr, 'image/svg+xml').documentElement, true);
        code.setAttribute('class', 'qr');
        code.setAttribute('role', 'img');
        code.setAttribute('aria-label', 'Холбоосын QR код');
        dialog('Холбоосыг одоо хуулж авна уу', [
          h('p', {}, `${when(made.expiresAt)} хүртэл хүчинтэй. Дахин харагдахгүй.`),
          h('p', { className: 'key' }, made.url),
          code,
        ]);
      },
      'Холбоос үүсгэх',
    );
  }

  function upload() {
    const file = h('input', { type: 'file', accept: '.csv,.xlsx,.json', required: true });
    const update = check(false);
    const result = h('p', { role: 'status' });
    let checked = '';
    dialog(
      'Файлаас оруулах',
      [
        h('p', { className: 'hint' }, 'Эхний мөр нь талбарын нэр байна. Эхлээд шалгаад, дахин дарахад оруулна. Нэг мөр алдаатай бол юу ч орохгүй.'),
        labelled('CSV, XLSX эсвэл JSON', file),
        labelled('Үндсэн түлхүүр нь таарвал шинэчилнэ', update),
        result,
      ],
      async () => {
        const chosen = file.files[0];
        const what = `${chosen.name}:${chosen.size}:${chosen.lastModified}:${update.checked}`;
        const body = { format: chosen.name.split('.').pop().toLowerCase(), content: await base64(chosen), update: update.checked, dryRun: checked !== what };
        const done = await api(`${manage}/import`, 'POST', body);
        if (body.dryRun) {
          checked = what;
          result.textContent = `Алдаа алга: ${done.created} шинэ, ${done.updated} шинэчлэгдэнэ. Оруулахын тулд дахин дарна уу.`;
          return false;
        }
        await load();
      },
      'Шалгаад оруулах',
    );
  }

  const format = select(
    [
      ['xlsx', 'XLSX'],
      ['csv', 'CSV'],
      ['json', 'JSON'],
    ],
    'xlsx',
    { 'aria-label': 'Файлын төрөл' },
  );
  view.replaceChildren(
    of
      ? h(
          'p',
          { className: 'row' },
          `${of.field} = ${of.value}`,
          button('Бүгдийг харах', () => go.open('records'), 'link'),
        )
      : '',
    h(
      'form',
      { className: 'bar', onsubmit: () => load() },
      labelled('Хайх', search),
      labelled('Хаанаас', filter),
      labelled('Эрэмбэ', order),
      labelled('Буурахаар', down),
      labelled('Архив', archived),
      d.state !== 'archived' && labelled('Хүснэгтэд засах', inPlace),
      h('button', { type: 'submit' }, 'Хайх'),
    ),
    h(
      'div',
      { className: 'row' },
      d.state !== 'archived' && button('Бичлэг нэмэх', add, 'main'),
      d.state !== 'archived' && button('Файлаас оруулах', upload),
      format,
      button('Татах', () => {
        const q = query();
        q.set('format', format.value);
        return save(`${base}/export?${q}`, `${d.code}.${format.value}`);
      }),
      drop,
    ),
    list,
  );
  await load();
}

export const actionNames = {
  create: 'үүсгэсэн',
  update: 'өөрчилсөн',
  delete: 'устгасан',
  archive: 'архивласан',
  unarchive: 'архиваас гаргасан',
  erase: 'ул мөргүй арилгасан',
  read: 'үзсэн',
  search: 'хайсан',
  exists: 'байгаа эсэхийг асуусан',
  export: 'татсан',
  import: 'файлаас оруулсан',
  send: 'илгээсэн',
  mandate: 'өмнөөс нь үйлдэх эрх өгсөн',
  'log.read': 'лог үзсэн',
  'database.create': 'бүртгэл үүсгэсэн',
  'database.publish': 'нийтэлсэн',
  'database.configure': 'тохиргоо өөрчилсөн',
  'database.archive': 'бүртгэл архивласан',
  'database.key': 'түлхүүр сольсон',
  'schema.draft': 'схемийн ноорог',
  'version.switch': 'хувилбар унтраасан, асаасан',
  'version.delete': 'хувилбар устгасан',
  'grant.save': 'эрх өгсөн',
  'grant.delete': 'эрх хассан',
  'service.save': 'үйлчилгээ өөрчилсөн',
  'service.delete': 'үйлчилгээ устгасан',
  'mandate.add': 'өмнөөс нь үйлдэх эрх нэмсэн',
  'mandate.delete': 'өмнөөс нь үйлдэх эрх хассан',
  'share.create': 'холбоос үүсгэсэн',
  'share.revoke': 'холбоос цуцалсан',
  'automation.save': 'автомат солилцоо өөрчилсөн',
  'automation.delete': 'автомат солилцоо устгасан',
};

export const logRow = (l) =>
  cells(
    when(l.at),
    actionNames[l.action] || l.action,
    [l.actorName, l.reader?.name || l.reader?.id, l.institution].filter(Boolean).join(' · '),
    [l.basis, l.consent && `зөвшөөрөл ${l.consent}`].filter(Boolean).join(' · '),
    l.changes
      ? h(
          'ul',
          {},
          l.changes.map((c) =>
            h(
              'li',
              {},
              c.secret
                ? `${c.field}: нууц утга өөрчлөгдсөн`
                : `${c.field}: ${shown(null, c.before) || '(хоосон)'} байсан, ${shown(null, c.after) || '(хоосон)'} болсон`,
            ),
          ),
        )
      : l.erased
        ? 'агуулгыг арилгасан'
        : l.fields.join(', '),
  );

export const logHeads = ['Хэзээ', 'Үйлдэл', 'Хэн', 'Үндэслэл', 'Талбар'];

async function historyOf(manage, id) {
  const { log } = await api(`${manage}/log?record=${id}`);
  return table(logHeads, log.map(logRow), 'Бичлэгийн түүх');
}
