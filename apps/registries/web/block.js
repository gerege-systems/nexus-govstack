// The analysts' tab: the registries there are, and for each its fields, its
// records, who may use it and what was done with it. The shell hands the page a
// launch token over the app bridge (/app-sdk.js, docs/APPS.md), and every call
// carries it.
import { $, api, button, dialog, guard, h, input, labelled, many, parsed, area, say, select, sure, table, cells, useToken, when } from './ui.js';
import { schemaView } from './schema.js';
import { recordsView } from './records.js';
import { peopleView } from './people.js';
import { accessView, exchangeView, logView, statisticsView, apiView, settingsView } from './manage.js';

let permissions = [];

const show = (...what) => $('view').replaceChildren(...what);

const states = { draft: 'ноорог', published: 'нийтэлсэн', archived: 'архивласан' };
const state = (d) => h('span', { className: d.state === 'published' ? 'pill good' : 'pill' }, states[d.state]);

async function databases() {
  const { databases: all } = await api('/v1/databases');
  say('');
  show(
    h(
      'div',
      { className: 'row' },
      h('h2', {}, 'Бүртгэлүүд'),
      button('Шинэ бүртгэл', () => create(all), 'main'),
    ),
    table(
      ['Нэр', 'Код', 'Төлөв', 'Байгууллага', 'Өөрчилсөн'],
      all.map((d) =>
        cells(
          button(d.name, () => open(d.code), 'link'),
          d.code,
          state(d),
          d.institution,
          when(d.modifiedAt),
        ),
      ),
      'Бүртгэлүүд',
    ),
  );
}

function create(all) {
  const name = input('', { required: true, maxLength: 300 });
  const code = input('', { required: true, pattern: '[A-Za-z][A-Za-z0-9_\\-]{0,39}' });
  const from = select([['', 'Хоосон схемээс'], ['json', 'JSON схемээс'], ...all.map((d) => [`=${d.code}`, `Хуулах: ${d.name}`])], '');
  const json = area('', { rows: 8 });
  const jsonField = labelled('Схем', json);
  jsonField.hidden = true;
  from.addEventListener('change', () => (jsonField.hidden = from.value !== 'json'));
  dialog(
    'Шинэ бүртгэл',
    [labelled('Нэр', name), labelled('Код', code, 'Хаягт орно: латин үсэг, тоо, зураас.'), labelled('Юунаас эхлэх', from), jsonField],
    async () => {
      const body = { name: name.value, code: code.value };
      if (from.value.startsWith('=')) body.from = from.value.slice(1);
      else if (from.value) body.schema = parsed(json.value, 'Схем');
      else body.schema = { type: 'object', properties: { ID: { type: 'string', title: 'Дугаар', primaryKey: true } }, required: ['ID'] };
      await api('/v1/databases', 'POST', body);
      await open(body.code, 'schema');
    },
    'Үүсгэх',
  );
}

const tabs = [
  ['records', 'Бичлэг', recordsView],
  ['schema', 'Схем', schemaView],
  ['access', 'Хандах эрх', accessView],
  ['exchange', 'Солилцоо', exchangeView],
  ['log', 'Лог', logView],
  ['statistics', 'Статистик', statisticsView],
  ['api', 'API', apiView],
  ['settings', 'Тохиргоо', settingsView],
];

async function open(code, tab, of) {
  const d = await api(`/v1/databases/${encodeURIComponent(code)}`);
  tab ||= d.state === 'draft' ? 'schema' : 'records';
  const view = h('div', { className: 'tab' });
  show(
    button('Бүх бүртгэл', databases, 'link'),
    h('h2', {}, d.name, ' ', h('small', {}, `${d.code}${d.versions.length ? ` · ${d.versions[0].version}` : ''} `, state(d))),
    h(
      'nav',
      { className: 'tabs', 'aria-label': 'Бүртгэлийн хэсэг' },
      tabs.map(([id, text]) => h('button', { type: 'button', 'aria-current': id === tab ? 'page' : null, onclick: () => open(code, id) }, text)),
    ),
    view,
  );
  say('');
  await tabs.find(([id]) => id === tab)[2](
    view,
    d,
    { open: (t = tab) => open(code, t), home: databases, records: (other, which) => open(other, 'records', which) },
    of,
  );
}

async function keys() {
  const { keys: all } = await api('/admin/keys');
  say('');
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Түлхүүр'), button('Түлхүүр гаргах', addKey, 'main')),
    h('p', { className: 'hint' }, 'Энэ блокийг дуудах систем бүр өөрийн түлхүүртэй байна. Аль бүртгэлийг ашиглахыг бүртгэлийн Хандах эрх хэсэгт заана.'),
    table(
      ['Систем', 'Эрх', 'Гаргасан', ''],
      all.map((k) =>
        cells(
          k.name,
          k.permissions.join(', '),
          when(k.created_at),
          k.revoked_at
            ? `хүчингүй болсон ${when(k.revoked_at)}`
            : sure('Хүчингүй болгох', async () => {
                await api(`/admin/keys/${encodeURIComponent(k.id)}`, 'DELETE');
                await keys();
              }),
        ),
      ),
      'Түлхүүрүүд',
    ),
  );
}

function addKey() {
  const name = input('', { required: true, maxLength: 200 });
  const rights = many(
    'Эрх',
    permissions.map((p) => [p, p]),
    [],
  );
  dialog(
    'Түлхүүр гаргах',
    [labelled('Системийн нэр', name), rights.el],
    async () => {
      if (!rights.value().length) throw new Error('Дор хаяж нэг эрх сонгоно уу.');
      const made = await api('/admin/keys', 'POST', { name: name.value, permissions: rights.value() });
      await keys();
      dialog('Түлхүүрийг одоо хуулж авна уу', [h('p', {}, 'Дахин харагдахгүй.'), h('p', { className: 'key' }, made.key)]);
    },
    'Гаргах',
  );
}

async function people() {
  await peopleView(show);
  say('');
}

let oldest = 0;
async function audit(before = 0) {
  const { entries } = await api(`/admin/audit${before ? `?before=${before}` : ''}`);
  if (entries.length) oldest = entries.at(-1).id;
  const rows = entries.map((e) => cells(when(e.at), e.action, e.target, e.actor));
  if (before)
    $('view')
      .querySelector('tbody')
      .append(...rows);
  else {
    say('');
    show(
      h('h2', {}, 'Аудит'),
      h('p', { className: 'hint' }, 'Түлхүүртэй холбоотой үйлдэл. Бүртгэл бүрийн лог нь тухайн бүртгэлийн Лог хэсэгт бий.'),
      table(['Хэзээ', 'Үйлдэл', 'Юунд', 'Хэн'], rows, 'Аудит'),
      h(
        'div',
        { id: 'older' },
        button('Өмнөхийг харах', () => audit(oldest)),
      ),
    );
  }
  if ($('older')) $('older').hidden = entries.length < 100;
}

async function start() {
  try {
    const config = await (await fetch('/config.json')).json();
    permissions = config.permissions;
    await new Promise((ok, fail) => {
      const s = document.createElement('script');
      s.src = config.sdk;
      s.onload = ok;
      s.onerror = fail;
      document.head.append(s);
    });
    // The SDK takes its host from the address, which whoever frames this page
    // writes: only this block's own platform is believed.
    if (!window.NexusApp.inHost || window.NexusApp.hostOrigin !== config.host) throw new Error('outside');
    useToken(window.NexusApp.launchToken || (await window.NexusApp.refreshToken()));
  } catch {
    say('Энэ блокийг Nexus дотроос нээнэ үү.', true);
    return;
  }
  window.NexusApp.ready().catch(() => {});
  $('top').append(
    button('Бүртгэлүүд', databases, 'link'),
    button('Түлхүүр', keys, 'link'),
    button('Хүн, эрх', people, 'link'),
    button('Аудит', () => audit(), 'link'),
  );
  $('top').hidden = false;
  await guard(databases)();
}
start();
