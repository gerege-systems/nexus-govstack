// Where services are made. The page keeps the whole definition, and sends it a
// moment after each change; the block says what still keeps it from being
// published.
import { wizard } from '/portal/files/form.js';
import {
  api,
  beforeLeaving,
  button,
  cells,
  check,
  dialog,
  fill,
  h,
  input,
  labelled,
  parsed,
  readPairs,
  pairsText,
  area,
  save,
  say,
  select,
  sure,
  table,
  when,
} from './ui.js';
import { bind, chooser, connections, everyField, freshID, idLine, mn, pieces } from './edit.js';
import { formView } from './forms.js';
import { rolesView } from './roles.js';
import { templatesView } from './page.js';
import { told } from './faults.js';

export async function services(show, go) {
  const { services: all } = await api('/v1/services');
  show(
    h(
      'div',
      { className: 'row' },
      h('h2', {}, 'Үйлчилгээ'),
      button('Шинэ үйлчилгээ', () => create(go), 'main'),
    ),
    table(
      ['Нэр', 'Код', 'Хувилбар', 'Өргөдөл', 'Өөрчилсөн', 'Хэн'],
      all.map((s) =>
        cells(
          button(mn(s.name) || s.key, () => go.service(s.key), 'link'),
          s.key,
          s.version ? `${s.version}${s.enabled ? '' : ' (унтраасан)'}${s.changed ? ', шинэ ноорогтой' : ''}` : 'ноорог',
          s.applications,
          when(s.changedAt),
          s.changedBy,
        ),
      ),
      'Үйлчилгээнүүд',
    ),
  );
}

const blank = (key, name) => ({
  key,
  name: { mn: name },
  type: 'Public',
  languages: ['mn', 'en'],
  messages: { applicant: true, operator: true },
  registrations: [{ id: 'registration_1', name: { mn: name }, mandatory: 'all' }],
  screens: [
    { id: 'form', kind: 'form', name: { mn: 'Мэдээлэл', en: 'Details' }, elements: [] },
    { id: 'send', kind: 'send', name: { mn: 'Илгээх', en: 'Send' } },
  ],
  roles: [{ id: 'review', name: { mn: 'Хянах ажилтан', en: 'Reviewer' }, kind: 'human', approved: { to: ['end'] }, rejected: { to: ['end'] }, sentBack: {} }],
  start: ['review'],
});

function create(go) {
  const name = input('', { required: true, maxLength: 200 });
  const key = input('', { required: true, pattern: '[a-z0-9][a-z0-9\\-]{0,99}' });
  const from = select([['blank', 'Хоосон маягтаас'], ['example', 'Жишээнээс: аж ахуйн нэгж бүртгүүлэх'], ['file', 'JSON файлаас']], 'blank'); // prettier-ignore
  const file = h('input', { type: 'file', accept: '.json,application/json' });
  const picked = labelled('Файл', file);
  picked.hidden = true;
  from.addEventListener('change', () => (picked.hidden = from.value !== 'file'));
  dialog(
    'Шинэ үйлчилгээ',
    [labelled('Нэр', name), labelled('Код', key, 'Хаягт орно: жижиг латин үсэг, тоо, зураас.'), labelled('Юунаас эхлэх', from), picked],
    async () => {
      let s = blank(key.value, name.value);
      if (from.value !== 'blank') {
        if (from.value === 'file' && !file.files.length) throw new Error('Файлаа сонгоно уу.');
        s = from.value === 'file' ? parsed(await file.files[0].text(), 'Файл') : await (await fetch('/web/example.json')).json();
        s.key = key.value;
        s.name = { ...(typeof s.name === 'object' ? s.name : {}), mn: name.value };
        if (from.value === 'example') delete s.name.en;
      }
      await api('/v1/services', 'POST', s);
      await go.service(key.value);
    },
    'Үүсгэх',
  );
}

let down = false;
addEventListener('pointerdown', () => (down = true), true);
for (const over of ['pointerup', 'pointercancel', 'dragend']) addEventListener(over, () => (down = false), true);
const pressed = () => down;

const tabs = [
  ['general', 'Ерөнхий', generalView],
  ['registrations', 'Бүртгэл', registrationsView],
  ['documents', 'Баримт', documentsView],
  ['form', 'Маягт', formView],
  ['roles', 'Алхам', rolesView],
  ['actions', 'Үйлдэл', actionsView],
  ['templates', 'Загвар', templatesView],
  ['trial', 'Турших', trialView],
  ['versions', 'Хувилбар', versionsView],
];

// tabOf is where a part of the service is edited.
function tabOf(s, id) {
  const inside = (all) => all?.some((e) => e.id === id || inside(e.elements));
  if (s.determinants?.some((x) => x.id === id) || id === '') return ['general', id];
  const r = s.registrations.find((x) => x.id === id || x.fees?.some((f) => f.id === id));
  if (r) return ['registrations', r.id];
  if (s.documents?.some((x) => x.id === id)) return ['documents', id];
  if (s.templates?.some((x) => x.id === id)) return ['templates', id];
  if (s.actions?.some((x) => x.id === id)) return ['actions', id];
  const role = s.roles.find((x) => x.id === id || inside(x.elements));
  if (role) return ['roles', role.id];
  return ['form', id];
}

export async function open(show, go, key, tab = 'form') {
  const at = `/v1/services/${encodeURIComponent(key)}`;
  let p = await api(at);
  const [{ connections: links }, { catalogs }, { institutions }, { Resources: groups }] = await Promise.all([api('/v1/connections'), api('/v1/catalogs'), api('/v1/institutions'), api('/scim/v2/Groups?count=200')]); // prettier-ignore

  const view = h('div', { className: 'design' });
  const faults = h('div', {});
  const head = h('div', {});
  const nav = h('nav', { className: 'tabs', 'aria-label': 'Үйлчилгээний хэсэг' });

  // Every state is kept as text, to go back to.
  let past = [];
  let now = JSON.stringify(p.service);
  let future = [];
  let timer = 0;
  let sending = null;

  const d = {
    s: p.service,
    part: '',
    tab,
    known: { connections: links, catalogs, institutions, groups: groups.map((g) => g.displayName) },
    wrong: (id) => p.faults.some((f) => f.where === id),
    changed() {
      const next = JSON.stringify(d.s);
      if (next === now) return;
      past = [...past.slice(-99), now];
      now = next;
      future = [];
      later();
    },
    redraw: () => draw(),
    soon,
    go: (to, part) => {
      d.tab = to;
      d.part = part;
      draw();
    },
    flush,
    api,
    at,
    published: () => p.versions.length,
  };
  // soon draws after a field was changed: when what was pressed got its click,
  // and with the focus where the person took it meanwhile.
  function soon() {
    const all = () => [...view.querySelectorAll('input, select, textarea, button, summary')];
    const again = () => {
      const i = all().indexOf(document.activeElement);
      draw();
      if (i >= 0) all()[i]?.focus();
    };
    if (pressed()) addEventListener('pointerup', () => setTimeout(again), { once: true });
    else setTimeout(again);
  }
  const later = () => {
    clearTimeout(timer);
    timer = setTimeout(() => flush().catch((e) => say(e.message, true)), 700);
    drawHead();
  };
  let sent = now;
  async function flush() {
    clearTimeout(timer);
    while (sending) await sending;
    if (sent === now) return;
    const text = now;
    sending = api(`${at}?changedAt=${encodeURIComponent(p.changedAt)}`, 'PUT', text);
    try {
      p = await sending;
      sent = text;
    } finally {
      sending = null;
    }
    drawHead();
  }
  beforeLeaving(flush);

  const travel = (from, to) => {
    if (!from.length) return;
    to.push(now);
    now = from.pop();
    d.s = JSON.parse(now);
    later();
    draw();
  };

  function drawHead() {
    fill(
      head,
      h(
        'div',
        { className: 'row' },
        h(
          'h2',
          {},
          mn(d.s.name),
          ' ',
          h(
            'small',
            {},
            [
              key,
              p.versions.length ? `${p.versions[0].version}-р хувилбар` : 'ноорог',
              p.versions.length && !p.enabled && 'унтраасан',
              sent === now ? 'хадгалсан' : 'хадгалж байна…',
            ]
              .filter(Boolean)
              .join(' · '),
          ),
        ),
        button('Буцаах', () => travel(past, future), past.length ? 'quiet' : 'quiet off'),
        button('Дахих', () => travel(future, past), future.length ? 'quiet' : 'quiet off'),
        button(
          'Нийтлэх',
          async () => {
            await flush();
            p = await api(`${at}/publish`, 'POST').catch(async (e) => {
              if (e.code === 'FAULTS') p.faults = e.details;
              drawHead();
              throw e;
            });
            draw();
            say(`${p.versions[0].version}-р хувилбарыг нийтэллээ. Иргэд өргөдөл гаргаж болно.`);
          },
          'main',
        ),
      ),
    );
    fill(
      faults,
      p.faults.length > 0 &&
        h(
          'details',
          { className: 'faults', open: faults.querySelector('details')?.open ?? false },
          h('summary', {}, `Нийтлэхээс өмнө засах зүйл: ${p.faults.length}`),
          h('ul', {}, p.faults.map((f) => h('li', {}, button(`${f.where ? `${f.where}: ` : ''}${told(f.message)}`, () => d.go(...tabOf(d.s, f.where)), 'link')))), // prettier-ignore
        ),
    );
  }

  function draw() {
    drawHead();
    fill(nav, tabs.map(([id, text]) => h('button', { type: 'button', 'aria-current': id === d.tab ? 'page' : null, onclick: () => d.go(id, '') }, text))); // prettier-ignore
    return tabs.find(([id]) => id === d.tab)[2](view, d, { go, show, state: () => p, reload: (t) => open(show, go, key, t || d.tab) });
  }
  show(
    button('Бүх үйлчилгээ', () => go.services(), 'link'),
    head,
    faults,
    nav,
    view,
  );
  await draw();
}

function generalView(view, d, { state, go, reload }) {
  const s = d.s;
  const b = bind(s, d);
  s.messages ||= {};
  const m = bind(s.messages, d);
  const languages = input(s.languages.join(', '), {
    onchange: () => {
      s.languages = languages.value.split(/[\s,]+/).filter(Boolean);
      if (!s.languages.length) s.languages = ['mn'];
      d.changed();
      d.redraw();
    },
  });
  const enabled = check(state().enabled, {
    onchange: async () => {
      await d.flush();
      await api(`${d.at}/enabled`, 'PUT', { enabled: enabled.checked });
      await reload();
      say(enabled.checked ? 'Асаалаа.' : 'Унтраалаа. Явж байгаа өргөдөл дуусна.');
    },
  });
  fill(
    view,
    h(
      'div',
      { className: 'panel wide' },
      b.words('Нэр', 'name', '', 0, () => d.soon()),
      b.words('Тайлбар', 'description', 'Порталд харагдана.', 3),
      b.pick('Хэнд харагдах', 'type', [['Public', 'Порталын жагсаалтад бүгдэд'], ['Private', 'Зөвхөн хаягийг нь мэдэх хүнд']]), // prettier-ignore
      labelled('Хэл', languages, 'Таслалаар: mn, en. Эхнийх нь үндсэн хэл.'),
      m.tick('Иргэн мессеж бичиж болно', 'applicant'),
      m.tick('Ажилтан мессеж бичиж болно', 'operator'),
      state().versions.length > 0 && labelled('Асаалттай', enabled, 'Унтраавал шинэ өргөдөл авахгүй.'),
      pieces('Нэрлэсэн нөхцөл', s, 'determinants', d, {
        hint: 'Олон газар хэрэглэх нөхцөлийг нэг удаа тодорхойлно. Жишээ нь «Хүнс худалдана».',
        add: 'Нөхцөл нэмэх',
        make: () => ({ id: freshID(s, 'condition'), name: {}, when: { field: everyField(s)[0]?.id || '', op: '=', value: '' } }),
        each: (x) => {
          const c = bind(x, d);
          return [c.words('Нэр', 'name'), idLine(x, 'determinant', d), c.when('Хэзээ', 'when', '')];
        },
      }),
      h('h3', {}, 'Файл'),
      h(
        'div',
        { className: 'row' },
        button('JSON татах', async () => {
          const url = URL.createObjectURL(new Blob([JSON.stringify(s, null, 2)], { type: 'application/json' }));
          h('a', { href: url, download: `${s.key}.json` }).click();
          setTimeout(() => URL.revokeObjectURL(url), 10_000);
        }),
        button('JSON-оор засах', () => {
          const text = area(JSON.stringify(s, null, 2), { rows: 24 });
          dialog('JSON-оор засах', labelled('Тодорхойлолт', text), () => {
            const next = parsed(text.value, 'Тодорхойлолт');
            next.key = s.key;
            d.s = next;
            d.changed();
            d.redraw();
          });
        }),
        sure('Үйлчилгээг устгах', async () => {
          await d.flush();
          await api(d.at, 'DELETE');
          await go.services();
        }),
      ),
    ),
  );
}

const subjects = [['', 'Үгүй'], ['all', 'Бүгдэд'], ['some', 'Нөхцөлтэй']]; // prettier-ignore
const documentNames = (d) => (d.s.documents || []).map((x) => [x.id, mn(x.name) || x.id]);

// need edits a document that is asked for.
export const need = (d) => ({
  add: 'Баримт нэмэх',
  make: () => {
    if (!d.s.documents?.length) throw new Error('Эхлээд Баримт хэсэгт баримтаа нэмнэ үү.');
    return { document: d.s.documents[0].id, how: 'upload' };
  },
  each: (n) => {
    const c = bind(n, d);
    return [
      c.pick('Баримт', 'document', documentNames(d)),
      c.pick('Яаж', 'how', [['upload', 'Файлаар оруулна'], ['bring', 'Эх хувийг ажилтанд үзүүлнэ'], ['sign', 'Ажилтны өмнө гарын үсэг зурна']]), // prettier-ignore
      c.tick('Заавал биш', 'optional'),
      c.when('Хэзээ хэрэгтэй'),
    ];
  },
});

function registrationsView(view, d) {
  const s = d.s;
  const entities = [['', 'Сонгоогүй'], ...d.known.institutions.map((i) => [i.id, mn(i.name)])];
  const befores = [['', 'Илгээхээс өмнө'], ...s.roles.map((r) => [r.id, `«${mn(r.name)}» алхмаас өмнө`]), ['end', 'Гэрчилгээ авахаас өмнө']];
  chooser(d, view, {
    list: () => s.registrations,
    name: (r) => mn(r.name) || r.id,
    empty: '',
    add: [['Бүртгэл нэмэх', () => ({ id: freshID(s, 'registration'), name: {}, mandatory: 'all' })]],
    extra: h('p', { className: 'hint' }, 'Нэг өргөдлөөр авах бүртгэл, зөвшөөрөл бүр. Иргэнд аль нь хамаатайг нөхцөлөөр тогтооно.'),
    panel: (r) => {
      const b = bind(r, d);
      const again = () => d.soon();
      return [
        b.words('Нэр', 'name', '', 0, again),
        idLine(r, 'registration', d),
        b.pick('Хариуцах байгууллага', 'entity', entities),
        b.words('Тайлбар', 'description', '', 2),
        b.words('Хуулийн үндэслэл', 'basis'),
        b.pick('Хэнд заавал хэрэгтэй', 'mandatory', subjects, '', again),
        r.mandatory === 'some' && b.when('Заавал байх нөхцөл', 'mandatoryWhen', ''),
        b.pick('Хэн сонгож болно', 'optional', subjects, '', again),
        r.optional === 'some' && b.when('Сонгож болох нөхцөл', 'optionalWhen', ''),
        pieces('Бүрдүүлэх баримт', r, 'documents', d, need(d)),
        pieces('Хураамж', r, 'fees', d, {
          add: 'Хураамж нэмэх',
          make: () => ({ id: freshID(s, 'fee'), name: {}, currency: 'MNT', amount: 1000 }),
          each: (f) => {
            const c = bind(f, d);
            return [
              c.words('Нэр', 'name'),
              idLine(f, '', d),
              h('div', { className: 'pair' }, c.number('Дүн', 'amount', '', { min: 0 }), c.line('Валют', 'currency', '', { maxLength: 3 })),
              c.formula('Эсвэл томьёогоор', 'formula', 'Жишээ нь 20000 + area * 500'),
              c.pick('Хэзээ төлөх', 'before', befores, 'Бэлэн мөнгө авдаг алхамтай бол илгээхээс өмнөхийг тэр алхам дээр төлж болно.'),
              c.when('Хэзээ авах'),
            ];
          },
        }),
        pieces('Үр дүнд олгох', r, 'results', d, {
          add: 'Олгох баримт нэмэх',
          make: () => ({ document: need(d).make().document }),
          each: (g) => {
            const c = bind(g, d);
            return [
              c.pick('Баримт', 'document', documentNames(d)),
              c.pick('Загвар', 'template', [['', 'Ажилтан файлаар оруулна'], ...(s.templates || []).map((t) => [t.id, mn(t.name) || t.id])]),
              c.line('Дугаарлалт', 'number', 'Жишээ нь C-{YEAR(TODAY())}-{number}'),
              c.number('Хүчинтэй сар', 'months', 'Хоосон бол хугацаагүй.', { min: 0, max: 1200, step: 1 }),
              c.tick('Гарын үсэгтэйг ажилтан буцааж оруулна', 'signed'),
              c.when('Хэзээ олгох'),
            ];
          },
        }),
      ];
    },
  });
}

function documentsView(view, d) {
  d.s.documents ||= [];
  chooser(d, view, {
    list: () => d.s.documents,
    name: (x) => mn(x.name) || x.id,
    empty: 'Баримт алга.',
    add: [['Баримт нэмэх', () => ({ id: freshID(d.s, 'document'), name: {} })]],
    extra: h('p', { className: 'hint' }, 'Иргэнээс авах болон иргэнд олгох баримтын төрлүүд. Хэрэглэхийг Бүртгэл, Алхам хэсэгт заана.'),
    panel: (x) => {
      const b = bind(x, d);
      return [
        b.words('Нэр', 'name', '', 0, () => d.soon()),
        idLine(x, 'document', d),
        b.words('Тайлбар', 'description', 'Хаанаас авах, ямар байх ёстой.', 2),
        b.many('Файлын төрөл (сонгоогүй бол PDF, зураг)', 'accept', [['application/pdf', 'PDF'], ['image/png', 'PNG'], ['image/jpeg', 'JPEG']]), // prettier-ignore
        b.number('Дээд хэмжээ, МБ', 'maxMB', 'Хоосон бол 10.', { min: 1, step: 1 }),
      ];
    },
  });
}

const steps = { call: 'Систем дуудах', set: 'Талбар бөглөх', validate: 'Маягтыг шалгах', go: 'Дэлгэц рүү шилжих', say: 'Дэлгэцэнд хэлэх', send: 'Иргэнд мессеж илгээх', pdf: 'Загвараас PDF гаргах' }; // prettier-ignore

function actionsView(view, d) {
  d.s.actions ||= [];
  const assign = (o, key, label, hint) => {
    const c = area(pairsText(o[key]), {
      rows: 3,
      onchange: () => {
        const all = readPairs(c.value);
        if (all.length) o[key] = all;
        else delete o[key];
        d.changed();
      },
    });
    return labelled(label, c, hint);
  };
  chooser(d, view, {
    list: () => d.s.actions,
    name: (a) => mn(a.name) || a.id,
    empty: 'Үйлдэл алга.',
    add: [['Үйлдэл нэмэх', () => ({ id: freshID(d.s, 'action'), name: {}, steps: [] })]],
    extra: h(
      'p',
      { className: 'hint' },
      'Товч дарах, талбар өөрчлөгдөх, эсвэл автомат алхамд юу болохыг заана. Дараагийн үе нь өмнөх нь амжилттай болсон үед хийгдэнэ.',
    ),
    panel: (a) => {
      const b = bind(a, d);
      return [
        b.words('Нэр', 'name', '', 0, () => d.soon()),
        idLine(a, 'action', d),
        b.when('Хэзээ хийх'),
        pieces('Үе', a, 'steps', d, {
          add: 'Үе нэмэх',
          make: () => ({ do: 'say', text: {} }),
          each: (t, redraw) => {
            const c = bind(t, d);
            const kind = select(Object.entries(steps), t.do, {
              onchange: () => {
                for (const k of Object.keys(t)) delete t[k];
                t.do = kind.value;
                if (t.do === 'call') t.method = 'GET';
                d.changed();
                redraw();
              },
            });
            const save = (hint) => assign(t, 'save', 'Бөглөх талбар', hint);
            return [
              labelled('Юу хийх', kind),
              t.do === 'call' && [
                h('div', { className: 'pair' }, c.pick('Холболт', 'connection', connections(d)), c.pick('Арга', 'method', ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map((x) => [x, x]))), // prettier-ignore
                c.line('Зам', 'path', 'Томьёог хаалтад: /people/{register}'),
                assign(t, 'query', 'Хаягийн параметр', 'Мөр бүрд нэр = томьёо.'),
                assign(t, 'send', 'Илгээх утга', 'Мөр бүрд нэр = томьёо. a.b нь доторх утга.'),
                c.formula('Амжилттай гэж үзэх нөхцөл', 'ok', 'Хариуг answer гэж уншина: answer.found = true'),
                c.words('Амжилтгүй үед хэлэх', 'fail'),
                save('Мөр бүрд талбар = томьёо. Жишээ нь name = answer.person.name'),
              ],
              t.do === 'set' && save('Мөр бүрд талбар = томьёо.'),
              t.do === 'go' && c.line('Хаашаа', 'to', `Дэлгэцийн код (${d.s.screens.map((x) => x.id).join(', ')}) эсвэл https хаяг.`),
              ['say', 'send'].includes(t.do) && c.words('Юу гэж', 'text', 'Утгыг хаалтад: Сайн байна уу, {name}', 2),
              t.do === 'pdf' && c.pick('Загвар', 'template', [['', 'Сонгоно уу'], ...(d.s.templates || []).map((x) => [x.id, mn(x.name) || x.id])]),
            ];
          },
        }),
      ];
    },
  });
}

async function trialView(view, d, { go }) {
  const claims = area('name = Туршилт Иргэн\nemail = turshilt@example.mn', { rows: 4 });
  const box = h('div', {});
  const start = async () => {
    await d.flush();
    const a = await api(`${d.at}/trial?lang=mn`, 'POST', { claims: Object.fromEntries(readPairs(claims.value).map((p) => [p.name, p.value])) });
    const at = `/v1/trial/applications/${a.application.id}`;
    const form = wizard(a, {
      lang: 'mn',
      pays: true,
      say,
      call: (method, path, body) => api(`${at}${path}?lang=mn`, method, body),
      download: (f) => save(`${at}/documents/${f.id}`, f.name),
      scan: async (image) => (await api('/v1/work/scan', 'POST', { image })).text,
      done: async () => {
        const after = await api(`${at}?lang=mn`);
        fill(
          box,
          h('h3', {}, `Илгээлээ: ${after.application.number}`),
          h('p', {}, 'Одоо ажилтны байрнаас шийдвэрлэж үзнэ үү. Туршилтын ажлыг зөвхөн админ харна.'),
          button('Ажил руу очих', () => go.desk(), 'main'),
        );
        say('');
      },
    });
    fill(box, form.el);
  };
  fill(
    view,
    h(
      'p',
      { className: 'hint' },
      'Нийтлээгүй ноорогоор жинхэнэ өргөдөл шиг бөглөж, илгээж, шийдвэрлэж үзнэ. Төлбөр авахгүй, статистикт орохгүй, өөр системийг «нэр-test» холболтоор л дуудна.',
    ),
    labelled('Нэвтэрсэн хүний мэдээлэл', claims, 'Мөр бүрд нэр = утга.'),
    button('Туршиж эхлэх', start, 'main'),
    box,
  );
}

function versionsView(view, d, { state }) {
  const versions = state().versions;
  fill(
    view,
    h('p', { className: 'hint' }, 'Нийтэлсэн хувилбар өөрчлөгдөхгүй. Эхэлсэн өргөдөл өөрийн хувилбараараа дуусна.'),
    table(
      ['Хувилбар', 'Нийтэлсэн', 'Хэн', ''],
      versions.map((v) =>
        cells(
          v.version,
          when(v.publishedAt),
          v.publishedBy,
          h(
            'div',
            { className: 'row' },
            button('JSON татах', () => save(`${d.at}/versions/${v.version}`, `${d.s.key}-${v.version}.json`)),
            sure('Ноорогт буцааж авах', async () => {
              d.s = await api(`${d.at}/versions/${v.version}`);
              d.changed();
              d.go('form', '');
              say(`${v.version}-р хувилбарыг ноорогт авлаа.`);
            }),
          ),
        ),
      ),
      'Хувилбарууд',
    ),
  );
}
