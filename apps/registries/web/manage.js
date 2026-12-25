// Who may use a registry, what it sends by itself, its log, and its settings.
import { api, area, button, check, dialog, h, inOrder, input, labelled, many, parsed, save, say, select, sure, table, cells, when } from './ui.js';
import { actionNames, logHeads, logRow } from './records.js';

export const services = {
  'data-list': 'Хайх, жагсаах',
  'data-read': 'Нэгийг унших',
  'data-exists': 'Байгаа эсэхийг асуух',
  'data-read-value': 'Нэг утга унших',
  'data-create': 'Нэмэх',
  'data-create-entries': 'Олныг нэмэх',
  'data-update': 'Өөрчлөх',
  'data-update-entries': 'Олныг өөрчлөх',
  'data-update-or-create': 'Өөрчлөх, эсвэл нэмэх',
  'data-validate': 'Бичихгүйгээр шалгах',
  'data-delete': 'Устгах',
  'data-delete-entries': 'Олныг устгах',
  'data-archive': 'Архивлах',
  'data-related': 'Харилцааг харах',
  'data-schema': 'Талбаруудыг харах',
  'data-export': 'Файлаар татах',
  'data-upload': 'Файл илгээх',
  'data-download': 'Файл татах',
};
export const serviceText = (name) => ({ '*': 'бүх үйлчилгээ', manage: 'бүртгэлийг удирдах' })[name] || services[name] || name;

const holders = { client: 'систем', staff: 'системийн ажилтнууд', person: 'хүн', group: 'бүлэг' };
const subjectText = (g) => ({ people: 'Иргэн өөрөө', anyone: 'Хүн бүр' })[g.subject] || `${g.name || g.subject} (${holders[g.subject.split(':')[0]]})`;

const mandateKinds = { guardian: 'асран хамгаалагч', parent: 'эцэг эх', representative: 'төлөөлөгч' };

const at = (d) => `/v1/databases/${encodeURIComponent(d.code)}`;

// fieldsOf are the names of all fields, those in groups too.
function fieldsOf(schema, before = '') {
  return inOrder(schema?.properties).flatMap(([n, f]) => [before + n, ...fieldsOf(f.type === 'array' ? f.items : f, `${before}${n}/`)]);
}

// limits are the parts of a form that say which fields and records are meant.
function limits(d, now = {}) {
  const names = fieldsOf(d.draft).map((n) => [n, n]);
  const all = check(!now.fields);
  const fields = many('Талбар', names, now.fields || []);
  const masked = many('Далдалж харуулах', names, now.masked || []);
  const filter = area(now.filter ? JSON.stringify(now.filter) : '', { rows: 2, placeholder: '{"field":"Аймаг","logic":"==","value":"Ховд"}' });
  fields.el.hidden = all.checked;
  all.addEventListener('change', () => (fields.el.hidden = all.checked));
  return {
    el: [
      labelled('Бүх талбар', all),
      fields.el,
      h(
        'details',
        {},
        h('summary', {}, 'Далдлах, зөвхөн зарим бичлэг'),
        masked.el,
        labelled('Бичлэгийн нөхцөл', filter, 'Хоосон бол бүх бичлэг. Нөхцөлийг all, any-гээр нийлүүлж болно.'),
      ),
    ],
    value: () => ({ fields: all.checked ? undefined : fields.value(), masked: masked.value(), filter: parsed(filter.value, 'Нөхцөл') }),
  };
}

export async function accessView(view, d, go) {
  const [{ grants }, { services: list }, { keys }, { Resources: people }, { Resources: groups }, { roles }, { mandates }] = await Promise.all([
    api(`${at(d)}/grants`),
    api(`${at(d)}/services`),
    api('/admin/keys'),
    api('/scim/v2/Users?count=200'),
    api('/scim/v2/Groups?count=200'),
    api('/v1/roles'),
    api(`${at(d)}/mandates`),
  ]);

  const editGrant = (g) => {
    const working = keys.filter((k) => !k.revoked_at);
    const who = select(
      [
        ...working.map((k) => [`client:${k.id}`, k.name]),
        ...groups.map((x) => [`group:${x.id}`, `${x.displayName} (бүлэг)`]),
        ...people.map((x) => [`person:${x.id}`, `${x.displayName || x.userName} (хүн)`]),
        ...working.map((k) => [`staff:${k.id}`, `${k.name}: ажилтнууд нь өөрсдийн эрхээр`]),
        ...(g && !g.name ? [[g.subject, g.subject]] : []),
        ['people', 'Иргэн өөрөө (иргэний үнэмлэхээр нэвтэрсэн)'],
        ...(d.classification === 'open' ? [['anyone', 'Хүн бүр, түлхүүргүй']] : []),
      ],
      g?.subject,
      { disabled: !!g },
    );
    const which = many(
      'Үйлчилгээ',
      [['*', 'Бүх үйлчилгээ'], ...list.map((s) => [s.name, serviceText(s.name)]), ['manage', 'Бүртгэлийг удирдах']],
      g?.services || [],
    );
    const role = select([['', 'Үйлчилгээг доороос сонгоно'], ...roles.map((r) => [r.code, r.name])], g?.role || '');
    const pick = () => (which.el.hidden = !!role.value);
    role.addEventListener('change', pick);
    pick();
    const own = check(g ? g.own : true);
    const consent = input(g?.consent);
    const part = limits(d, g);
    const parts = [
      labelled('Хэнд', who),
      labelled('Загвар', role),
      which.el,
      labelled('Иргэнд зөвхөн өөрийнх нь бичлэг', own),
      part.el,
      h(
        'details',
        {},
        h('summary', {}, 'Зөвшөөрөл шаардах'),
        labelled('Consent блокийн гэрээний дугаар', consent, 'Хүсэлт бүр зөвшөөрлийн дугаар, хэний тухайг хэлнэ. Зөвшөөрлөө цуцалмагц харагдахгүй.'),
      ),
    ];
    dialog('Хандах эрх', parts, async () => {
      await api(`${at(d)}/grants/${encodeURIComponent(who.value)}`, 'PUT', {
        services: role.value ? undefined : which.value(),
        role: role.value || undefined,
        consent: consent.value.trim() || undefined,
        own: who.value === 'people' && own.checked,
        ...part.value(),
      });
      await go.open();
    });
  };

  const addMandate = () => {
    const holder = input('', { required: true });
    const person = input('', { required: true });
    const kind = select(Object.entries(mandateKinds), 'guardian');
    const basis = input('', { required: true });
    const until = input('', { type: 'date' });
    dialog(
      'Өмнөөс нь үйлдэх эрх',
      [
        labelled('Үйлдэх хүний дугаар', holder),
        labelled('Хэний өмнөөс (дугаар)', person),
        labelled('Хэн нь', kind),
        labelled('Үндэслэл', basis, 'Шүүхийн шийдвэр, итгэмжлэлийн дугаар. Тухайн хүн үүнийг харна.'),
        labelled('Хүртэл', until, 'Хоосон бол хугацаагүй.'),
      ],
      async () => {
        const end = until.value ? new Date(`${until.value}T23:59:59`).toISOString() : undefined;
        const body = { holder: holder.value, person: person.value, kind: kind.value, basis: basis.value, until: end };
        await api(`${at(d)}/mandates`, 'POST', body);
        await go.open();
      },
    );
  };

  const editService = (s) => {
    const name = input(s?.name, { required: true, disabled: !!s, pattern: '[a-z][a-z0-9\\-]{1,59}' });
    const kind = select(
      [
        'list',
        'read',
        'exists',
        'create',
        'create-entries',
        'update',
        'update-entries',
        'update-or-create',
        'validate',
        'delete',
        'delete-entries',
        'archive',
      ].map((k) => [k, serviceText(`data-${k}`)]),
      s?.kind || 'list',
    );
    const visible = check(s ? s.visible : true);
    const description = input(s?.description);
    const part = limits(d, s);
    dialog(
      'Үйлчилгээ',
      [labelled('Нэр', name), s ? null : labelled('Юу хийдэг', kind), labelled('Тайлбар', description), labelled('Нээлттэй', visible), part.el],
      async () => {
        await api(`${at(d)}/services/${encodeURIComponent(name.value)}`, 'PUT', {
          kind: s ? s.kind : kind.value,
          description: description.value,
          visible: visible.checked,
          ...part.value(),
        });
        await go.open();
      },
    );
  };

  view.replaceChildren(
    h(
      'div',
      { className: 'row' },
      h('h3', {}, 'Хэн ашиглах'),
      button('Эрх өгөх', () => editGrant(), 'main'),
    ),
    table(
      ['Хэн', 'Үйлчилгээ', 'Талбар', 'Бичлэг', ''],
      grants.map((g) =>
        cells(
          button(subjectText(g), () => editGrant(g), 'link'),
          (g.role ? `${roles.find((r) => r.code === g.role)?.name || g.role}: ` : '') + g.services.map(serviceText).join(', '),
          (g.fields ? g.fields.join(', ') : 'бүгд') + (g.masked.length ? `. Далдалсан: ${g.masked.join(', ')}` : ''),
          (g.own ? 'өөрийнх нь' : g.filter ? JSON.stringify(g.filter) : 'бүгд') + (g.consent ? `. Зөвшөөрөлтэй нь (гэрээ ${g.consent})` : ''),
          sure('Хасах', async () => {
            await api(`${at(d)}/grants/${encodeURIComponent(g.subject)}`, 'DELETE');
            await go.open();
          }),
        ),
      ),
      'Хандах эрх',
    ),
    h('div', { className: 'row' }, h('h3', {}, 'Өмнөөс нь үйлдэх'), button('Нэмэх', addMandate, 'main')),
    h('p', { className: 'hint' }, 'Асран хамгаалагч, төлөөлөгч нь өөр хүний бичлэгийг тэр хүний эрхийн хүрээнд ашиглана.'),
    table(
      ['Хэн', 'Хэний өмнөөс', 'Үндэслэл', 'Хүртэл', ''],
      mandates.map((m) =>
        cells(
          m.holder,
          m.person,
          `${mandateKinds[m.kind]}: ${m.basis}`,
          when(m.until) || 'хугацаагүй',
          sure('Хасах', async () => {
            await api(`${at(d)}/mandates/${m.id}`, 'DELETE');
            await go.open();
          }),
        ),
      ),
      'Өмнөөс нь үйлдэх эрх',
    ),
    h(
      'div',
      { className: 'row' },
      h('h3', {}, 'Үйлчилгээ'),
      button('Шинэ үйлчилгээ', () => editService(), 'main'),
    ),
    table(
      ['Нэр', 'Юу хийдэг', 'Төлөв', 'Дуудсан', ''],
      list.map((s) =>
        cells(
          button(s.name, () => editService(s), 'link'),
          services[`data-${s.kind}`],
          s.visible ? 'нээлттэй' : 'хаалттай',
          String(s.usedCount),
          sure('Устгах', async () => {
            await api(`${at(d)}/services/${encodeURIComponent(s.name)}`, 'DELETE');
            await go.open();
          }),
        ),
      ),
      'Үйлчилгээ',
    ),
  );
}

export async function exchangeView(view, d, go) {
  const [{ automations }, { shares }] = await Promise.all([api(`${at(d)}/automations`), api(`${at(d)}/shares`)]);
  const pairs = (text, what) => {
    const all = text
      .split('\n')
      .map((x) => x.trim())
      .filter(Boolean)
      .map((x) => x.split(' = '));
    if (all.some((x) => x.length !== 2)) throw new Error(`${what}: мөр бүр "нэр = утга" байна.`);
    return Object.fromEntries(all);
  };
  const lines = (o) =>
    Object.entries(o || {})
      .map((x) => x.join(' = '))
      .join('\n');

  const edit = (a) => {
    const name = input(a?.name, { required: true, disabled: !!a, pattern: '[a-z][a-z0-9\\-]{1,59}' });
    const enabled = check(a ? a.enabled : true);
    const every = input(a?.everySeconds || 60, { type: 'number', min: 10 });
    const to = input(a?.database || a?.url, { required: true });
    const auth = input('', { type: 'password', autocomplete: 'off', placeholder: a?.hasAuthorization ? 'хэвээр үлдээх' : '' });
    const when_ = area(a?.when ? JSON.stringify(a.when) : '', { rows: 2 });
    const map = area(lines(a?.map), { rows: 4, required: true });
    const back = area(lines(a?.back), { rows: 2 });
    dialog(
      'Автомат солилцоо',
      [
        labelled('Нэр', name),
        labelled('Ажиллуулах', enabled),
        labelled('Хэдэн секунд тутам', every),
        labelled('Хаашаа', to, 'Энэ блокийн өөр бүртгэлийн код, эсвэл https хаяг.'),
        labelled('Authorization толгой', auth, 'Зөвхөн https хаягт.'),
        labelled('Аль бичлэгийг', when_, 'Нөхцөл JSON-оор. Хоосон бол бүгд.'),
        labelled('Юуг илгээх', map, 'Мөр бүр: очих нэр = {Талбар}'),
        labelled('Хариунаас авах', back, 'Мөр бүр: талбар = хариуны/зам'),
      ],
      async () => {
        const outside = to.value.includes('://');
        await api(`${at(d)}/automations/${encodeURIComponent(name.value)}`, 'PUT', {
          enabled: enabled.checked,
          everySeconds: Number(every.value),
          database: outside ? undefined : to.value,
          url: outside ? to.value : undefined,
          authorization: outside && auth.value ? auth.value : undefined,
          when: parsed(when_.value, 'Нөхцөл'),
          map: pairs(map.value, 'Юуг илгээх'),
          back: pairs(back.value, 'Хариунаас авах'),
        });
        await go.open();
      },
    );
  };

  view.replaceChildren(
    h(
      'div',
      { className: 'row' },
      h('h3', {}, 'Автомат солилцоо'),
      button('Нэмэх', () => edit(), 'main'),
    ),
    h('p', { className: 'hint' }, 'Нөхцөлд таарсан бичлэгийг өөр бүртгэл рүү хуулах, эсвэл өөр системд илгээнэ.'),
    table(
      ['Нэр', 'Хаашаа', 'Сүүлд', 'Илгээсэн', 'Алдаа', ''],
      automations.map((a) =>
        cells(
          button(a.name, () => edit(a), 'link'),
          a.database || a.url,
          a.enabled ? when(a.lastAt) : 'унтраасан',
          String(a.done),
          a.failed ? `${a.failed}: ${a.lastError}` : a.lastError,
          sure('Устгах', async () => {
            await api(`${at(d)}/automations/${encodeURIComponent(a.name)}`, 'DELETE');
            await go.open();
          }),
        ),
      ),
      'Автомат солилцоо',
    ),
    h('h3', {}, 'Хуваалцсан холбоос'),
    h('p', { className: 'hint' }, 'Бичлэгийн цонхноос үүсгэнэ.'),
    table(
      ['Талбар', 'Тэмдэглэл', 'Хэн', 'Дуусах', 'Нээсэн', ''],
      shares.map((s) =>
        cells(
          s.fields.join(', '),
          [s.note, s.openers && 'зөвхөн сонгосон хүмүүст', s.consent && 'зөвшөөрөлтэй үед'].filter(Boolean).join('. '),
          s.createdBy,
          when(s.expiresAt),
          String(s.opened),
          s.revokedAt
            ? 'цуцалсан'
            : sure('Цуцлах', async () => {
                await api(`${at(d)}/shares/${s.id}`, 'DELETE');
                await go.open();
              }),
        ),
      ),
      'Холбоосууд',
    ),
  );
}

export async function logView(view, d) {
  const action = select([['', 'Бүх үйлдэл'], ...Object.entries(actionNames)], '');
  const person = input('');
  const from = input('', { type: 'date' });
  const to = input('', { type: 'date' });
  const list = h('div', {});
  async function load(before) {
    const q = new URLSearchParams({ limit: 100 });
    for (const [k, c] of Object.entries({ action, person, from, to })) if (c.value) q.set(k, c.value);
    if (before) q.set('before', before);
    const { log } = await api(`${at(d)}/log?${q}`);
    const more = log.length === 100 && button('Өмнөхийг харах', () => load(log.at(-1).id));
    list.replaceChildren(table(logHeads, log.map(logRow), 'Лог'), more || '');
  }
  view.replaceChildren(
    h(
      'form',
      { className: 'bar', onsubmit: () => load() },
      labelled('Үйлдэл', action),
      labelled('Хэний тухай (дугаар)', person),
      labelled('Эхлэх', from),
      labelled('Дуусах', to),
      h('button', { type: 'submit' }, 'Шүүх'),
    ),
    h(
      'div',
      { className: 'row' },
      button('Логийг шалгах', async () => {
        let valid = true;
        let checked = 0;
        for (let next = ''; ;) {
          const o = await api(`/v1/log/verify${next}`);
          valid &&= o.valid;
          checked += o.checked;
          if (!o.more || !valid) break;
          next = `?after=${o.head.position}`;
        }
        say(valid ? `Лог бүрэн бүтэн: ${checked} мөр шалгалаа.` : 'Логийн зарим мөрийг өөрчилсөн эсвэл устгасан байна.', !valid);
      }),
    ),
    list,
  );
  await load();
}

export async function statisticsView(view, d) {
  const days = select(
    [
      ['7', '7 өдөр'],
      ['30', '30 өдөр'],
      ['365', '1 жил'],
    ],
    '30',
  );
  const by = select([['', 'Бүлэглэхгүй']], '');
  const period = select(
    [
      ['', 'утгаар'],
      ['month', 'сараар'],
      ['year', 'жилээр'],
    ],
    '',
  );
  const out = h('div', {});
  async function load() {
    const q = new URLSearchParams({ days: days.value });
    if (by.value) q.set('groupBy', by.value);
    if (by.value && period.value) q.set('period', period.value);
    const s = await api(`${at(d)}/statistics?${q}`);
    if (by.options.length === 1) by.append(...s.groupable.map((n) => h('option', { value: n }, n)));
    const total = {};
    for (const day of s.days) for (const [a, n] of Object.entries(day.actions)) total[a] = (total[a] || 0) + n;
    out.replaceChildren(
      h(
        'dl',
        { className: 'numbers' },
        [
          ['Бичлэг', s.records],
          ['Архив', s.archived],
          ['Файл', s.files],
          ['Файлын хэмжээ, МБ', (s.fileBytes / 1048576).toFixed(1)],
        ].map(([k, v]) => h('div', {}, h('dt', {}, k), h('dd', {}, String(v)))),
      ),
      s.groups
        ? table(
            [by.value, 'Бичлэг'],
            s.groups.map((g) => cells(g.value || '(хоосон)', String(g.count))),
            'Бүлгээр',
          )
        : '',
      table(
        ['Үйлдэл', 'Бичлэг'],
        Object.entries(total).map(([a, n]) => cells(actionNames[a] || a, String(n))),
        'Энэ хугацаанд хийсэн үйлдэл',
      ),
      table(
        ['Өдөр', 'Үүсгэсэн', 'Өөрчилсөн', 'Үзсэн'],
        s.days
          .filter((x) => Object.keys(x.actions).length)
          .reverse()
          .map((x) => cells(x.day, ...['create', 'update', 'read'].map((a) => String(x.actions[a] || 0)))),
        'Өдрөөр',
      ),
      table(
        ['Үйлчилгээ', 'Дуудсан', 'Татгалзсан'],
        s.services.map((x) => cells(x.service, String(x.calls), String(x.refused))),
        'Үйлчилгээний ашиглалт',
      ),
    );
  }
  view.replaceChildren(
    h(
      'form',
      { className: 'bar', onsubmit: load },
      labelled('Хугацаа', days),
      labelled('Бүлэглэх', by),
      labelled('Огноог', period),
      h('button', { type: 'submit' }, 'Харах'),
    ),
    out,
  );
  await load();
}

export async function apiView(view, d) {
  if (!d.versions.length) {
    view.replaceChildren(h('p', { className: 'hint' }, 'Нийтэлсний дараа API үүснэ.'));
    return;
  }
  const version = select(
    d.versions.map((v) => [v.version, v.version]),
    d.versions[0].version,
  );
  const out = h('div', {});
  async function load() {
    const path = `/data/${d.code}/${version.value}/openapi.json`;
    const doc = await api(path);
    const content =
      doc.paths[`/data/${d.code}/${version.value}/create`]?.post.requestBody.content['application/json'].schema.properties.write.properties.content;
    const fields = (s, before = '') =>
      Object.entries(s?.properties || {}).flatMap(([n, f]) => [
        cells(
          before + n,
          [f.type, f.format].filter(Boolean).join(', '),
          [f.title, f.description].filter(Boolean).join('. '),
          f.examples ? JSON.stringify(f.examples[0]) : '',
        ),
        ...(f.type === 'object' || f.type === 'array' ? fields(f.items || f, `${before}${n}/`) : []),
      ]);
    out.replaceChildren(
      h(
        'div',
        { className: 'row' },
        button('OpenAPI татах', () => save(path, `${d.code}-${version.value}.openapi.json`)),
      ),
      table(
        ['Арга', 'Хаяг', 'Юу хийдэг'],
        Object.entries(doc.paths).flatMap(([p, ops]) => Object.entries(ops).map(([m, o]) => cells(m.toUpperCase(), h('code', {}, p), o.summary))),
        'Хаягууд',
      ),
      table(['Талбар', 'Төрөл', 'Утга', 'Жишээ'], fields(content), 'Талбарууд'),
    );
  }
  version.addEventListener('change', () => load().catch((e) => say(e.message, true)));
  view.replaceChildren(labelled('Хувилбар', version), out);
  await load();
}

export function settingsView(view, d, go) {
  const c = {
    name: input(d.name, { required: true, maxLength: 300 }),
    description: area(d.description, { rows: 3 }),
    institution: input(d.institution),
    group: input(d.group),
    classification: select(
      [
        ['open', 'Нээлттэй'],
        ['restricted', 'Хязгаартай'],
        ['confidential', 'Нууцлалтай'],
      ],
      d.classification,
    ),
    retentionDays: input(d.retentionDays, { type: 'number', min: 0 }),
    requireReader: check(d.requireReader),
    requireBasis: check(d.requireBasis),
    sharing: check(d.sharing),
  };
  const save_ = async () => {
    await api(at(d), 'PUT', {
      name: c.name.value,
      description: c.description.value,
      institution: c.institution.value,
      group: c.group.value,
      classification: c.classification.value,
      retentionDays: Number(c.retentionDays.value),
      requireReader: c.requireReader.checked,
      requireBasis: c.requireBasis.checked,
      sharing: c.sharing.checked,
    });
    await go.open();
    say('Хадгаллаа.');
  };
  const then = (path, method, body) => async () => {
    await api(path, method, body);
    await go.open();
  };
  view.replaceChildren(
    h(
      'form',
      { onsubmit: save_ },
      labelled('Нэр', c.name),
      labelled('Тайлбар', c.description),
      labelled('Хариуцсан байгууллага', c.institution),
      labelled('Бүлэг', c.group),
      labelled('Ангилал', c.classification, 'Нээлттэй бол хувийн биш мэдээллийг хүн бүрд уншуулж болно.'),
      labelled('Архивласан бичлэгийг хадгалах хоног', c.retentionDays, '0 бол хугацаагүй. Хугацаа дуусмагц ул мөргүй арилгана.'),
      labelled('Хэн асууж байгааг заавал хэлүүлнэ', c.requireReader),
      labelled('Ямар үндэслэлээр асууж байгааг заавал хэлүүлнэ', c.requireBasis),
      labelled('Бичлэгийг холбоосоор хуваалцаж болно', c.sharing),
      h('button', { type: 'submit' }, 'Хадгалах'),
    ),
    h('h3', {}, 'Нууц талбарын түлхүүр'),
    h(
      'p',
      { className: 'hint' },
      d.hasEncryptionKey
        ? 'Түлхүүртэй. Шинээр гаргавал бүх нууцыг дахин шифрлэж, хуучин түлхүүр ажиллахгүй болно.'
        : 'Түлхүүргүй. Нууц талбартай бол хэрэгтэй.',
    ),
    (d.hasEncryptionKey ? sure : (text, fn) => button(text, fn, 'main'))('Түлхүүр гаргах', async () => {
      const { key } = await api(`${at(d)}/key`, 'PUT', {});
      await go.open();
      dialog('Түлхүүрийг одоо хуулж авна уу', [h('p', {}, 'Дахин харагдахгүй. Нууц талбарыг харах системд өгнө.'), h('p', { className: 'key' }, key)]);
    }),
    h('h3', {}, 'Хувилбарууд'),
    table(
      ['Хувилбар', 'Нийтэлсэн', '', ''],
      d.versions.map((v) =>
        cells(
          v.version,
          when(v.publishedAt),
          button(v.disabled ? 'Асаах' : 'Унтраах', then(`${at(d)}/versions/${encodeURIComponent(v.version)}`, 'PUT', { disabled: !v.disabled })),
          sure('Устгах', then(`${at(d)}/versions/${encodeURIComponent(v.version)}`, 'DELETE')),
        ),
      ),
      'Хувилбарууд',
    ),
    h('h3', {}, 'Бүртгэлийг хаах'),
    h(
      'div',
      { className: 'row' },
      button(d.state === 'archived' ? 'Архиваас гаргах' : 'Архивлах', then(`${at(d)}/archive`, 'POST', { archived: d.state !== 'archived' })),
      sure('Устгах', async () => {
        await api(`/database/${d.id}`, 'DELETE');
        await go.home();
      }),
    ),
  );
}
