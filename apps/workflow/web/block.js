// The administrators' page: processes are drawn here, and watched while they
// run. The shell hands the page a launch token over the app bridge (/app-sdk.js,
// docs/APPS.md), and every call carries it.
import { $, api, button, cells, check, dialog, guard, h, input, labelled, leave, many, save, say, sure, table, useToken, when } from './ui.js';
import { blank, designerView } from './designer.js';
import { begin, instance, instances, log, overview, tasks } from './runs.js';
import { connections, people, triggers } from './settings.js';

let permissions = [];

const show = (...what) => $('view').replaceChildren(...what.flat(9).filter(Boolean));

// mark shows which part this is. What is set up once is listed beside the page,
// under one button of the menu.
const SETUP = 'Тохиргоо';
function mark(section) {
  const beside = [...$('side').children].some((b) => b.textContent === section);
  for (const b of [...$('top').children, ...$('side').children])
    b.setAttribute('aria-current', b.textContent === section || (beside && b.textContent === SETUP) ? 'page' : 'false');
  $('side').hidden = !beside;
}

// go is where one view leads to another.
const under =
  (section, fn) =>
  (...a) => {
    mark(section);
    return fn(...a);
  };
const go = {
  home: under('Тойм', () => overview(show, go)),
  processes: under('Процесс', () => processes()),
  instances: under('Явц', (which) => instances(show, go, which)),
  instance: under('Явц', (id) => instance(show, go, id)),
};

async function processes() {
  const { processes: all } = await api('/v1/processes');
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Процессууд'), button('Шинэ процесс', create, 'main')),
    table(
      ['Нэр', 'Код', 'Хувилбар', 'Явж байна', 'Гацсан', 'Дууссан', 'Өөрчилсөн'],
      all.map((p) =>
        cells(
          button(p.name, () => open(p.key), 'link'),
          p.key,
          (p.version ? `${p.version}${p.enabled ? '' : ' (унтраасан)'}` : 'ноорог') + (p.version && p.draftIsNewer ? ', шинэ ноорогтой' : ''),
          p.running,
          p.failed,
          p.ended,
          when(p.changedAt),
        ),
      ),
      'Процессууд',
    ),
  );
}

function create() {
  const name = input('', { required: true, maxLength: 150 });
  const key = input('', { required: true, pattern: '[A-Za-z_][A-Za-z0-9_.\\-]{0,99}' });
  const file = h('input', { type: 'file', accept: '.bpmn,.xml' });
  file.addEventListener('change', () => (key.required = name.required = !file.files.length));
  dialog(
    'Шинэ процесс',
    [
      labelled('Нэр', name),
      labelled('Код', key, 'Хаягт орно: латин үсэг, тоо, зураас.'),
      labelled('Эсвэл BPMN 2.0 файлаас', file, 'Нэр, код нь хоосон бол файлынхыг авна.'),
    ],
    async () => {
      let model = blank(key.value, name.value);
      if (file.files.length) {
        ({ model } = await api('/v1/check', 'POST', await file.files[0].text(), { 'Content-Type': 'application/xml' }));
        if (key.value) model.key = key.value;
        if (name.value) model.name = name.value;
      }
      await api('/v1/processes', 'POST', model);
      await open(model.key);
    },
    'Үүсгэх',
  );
}

const tabs = [
  ['draw', 'Зураг', designerView],
  ['versions', 'Хувилбар', versionsView],
  ['settings', 'Тохиргоо', settingsView],
];

async function open(key, tab = 'draw') {
  await leave();
  const p = await api(`/v1/processes/${encodeURIComponent(key)}`);
  const view = h('div', {});
  const away = (fn) => async () => {
    await leave();
    say('');
    await fn();
  };
  show(
    button('Бүх процесс', away(processes), 'link'),
    h(
      'div',
      { className: 'row' },
      h(
        'h2',
        {},
        p.name,
        ' ',
        h('small', {}, `${p.key} · ${p.version ? `${p.version}-р хувилбар` : 'ноорог'}${p.version && !p.enabled ? ' · унтраасан' : ''}`),
      ),
      p.version > 0 && p.enabled && button('Эхлүүлэх', () => begin(p, { instance: (id) => leave().then(() => go.instance(id)) })),
      p.version > 0 && button('Явц', away(() => go.instances({ process: p.key }))), // prettier-ignore
    ),
    h(
      'nav',
      { className: 'tabs', 'aria-label': 'Процессын хэсэг' },
      tabs.map(([id, text]) => h('button', { type: 'button', 'aria-current': id === tab ? 'page' : null, onclick: away(() => open(key, id)) }, text)),
    ),
    view,
  );
  await tabs.find(([id]) => id === tab)[2](view, p, { open: (t = tab) => open(key, t), home: processes });
}

async function versionsView(view, p) {
  view.replaceChildren(
    h('p', { className: 'hint' }, 'Нийтэлсэн хувилбар өөрчлөгдөхгүй. Явж байгаа процесс эхэлсэн хувилбараараа дуусна.'),
    table(
      ['Хувилбар', 'Нийтэлсэн', 'Хэн', ''],
      p.versions.map((v) =>
        cells(
          v.version,
          when(v.publishedAt),
          v.publishedBy,
          button('BPMN татах', () => save(`/v1/processes/${encodeURIComponent(p.key)}/bpmn?version=${v.version}`, `${p.key}-${v.version}.bpmn`)),
        ),
      ),
      'Хувилбарууд',
    ),
  );
}

async function settingsView(view, p, go) {
  const { Resources: groups } = await api('/scim/v2/Groups?count=200');
  const enabled = check(p.enabled);
  const known = groups.map((g) => [g.displayName, g.displayName]);
  const starters = many('Хэн эхлүүлж болох', [...known, ...p.starters.filter((s) => !groups.some((g) => g.displayName === s)).map((s) => [s, s])], p.starters);
  const keepDays = h('input', { type: 'number', min: 0, max: 36500, value: p.keepDays });
  view.replaceChildren(
    h(
      'form',
      {
        onsubmit: async () => {
          await api(`/v1/processes/${encodeURIComponent(p.key)}`, 'PUT', {
            enabled: enabled.checked,
            starters: starters.value(),
            keepDays: Number(keepDays.value),
          });
          await go.open();
          say('Хадгаллаа.');
        },
      },
      labelled('Асаалттай', enabled, 'Унтраавал шинээр эхлэхгүй. Явж байгаа нь дуусна.'),
      starters.el,
      h('p', { className: 'hint' }, 'Бүлэг сонгоогүй бол эрхтэй систем бүр эхлүүлнэ.'),
      labelled('Дууссаныг хадгалах хоног', keepDays, '0 бол устгахгүй. Лог үлдэнэ.'),
      h('button', { type: 'submit' }, 'Хадгалах'),
    ),
    sure('Процессыг устгах', async () => {
      await api(`/v1/processes/${encodeURIComponent(p.key)}`, 'DELETE');
      await go.home();
    }),
  );
}

const rights = {
  'workflow.design': 'Процесс зурах, нийтлэх',
  'workflow.run': 'Процесс эхлүүлэх, мессеж илгээх',
  'workflow.tasks': 'Хүмүүсийн даалгаврыг авах, гүйцэтгэх',
  'workflow.manage': 'Явцыг хянах, засах',
  'workflow.people': 'Хүн, бүлэг шинэчлэх (SCIM)',
  webhooks: 'Мэдэгдэл хүлээн авах',
};

async function keys() {
  const { keys: all } = await api('/admin/keys');
  say('');
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Түлхүүр'), button('Түлхүүр гаргах', addKey, 'main')),
    h('p', { className: 'hint' }, 'Энэ блокийг дуудах систем бүр өөрийн түлхүүртэй байна.'),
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
  const can = many(
    'Эрх',
    permissions.map((p) => [p, rights[p] || p]),
    [],
  );
  dialog(
    'Түлхүүр гаргах',
    [labelled('Системийн нэр', name), can.el],
    async () => {
      if (!can.value().length) throw new Error('Дор хаяж нэг эрх сонгоно уу.');
      const made = await api('/admin/keys', 'POST', { name: name.value, permissions: can.value() });
      await keys();
      dialog('Түлхүүрийг одоо хуулж авна уу', [h('p', {}, 'Дахин харагдахгүй.'), h('p', { className: 'key' }, made.key)]);
    },
    'Гаргах',
  );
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
      h('p', { className: 'hint' }, 'Түлхүүр, хүн, бүлэгтэй холбоотой үйлдэл. Процессын лог нь Лог хэсэгт бий.'),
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
  const item = (text, fn) =>
    button(
      text,
      async () => {
        await leave();
        say('');
        await under(text, fn)();
      },
      'link',
    );
  $('top').append(
    item('Тойм', () => overview(show, go)),
    item('Даалгавар', () => tasks(show, go)),
    item('Явц', () => instances(show, go)),
    item('Процесс', processes),
    button(SETUP, () => $('side').firstChild.click(), 'link'),
  );
  $('side').append(
    item('Эхлүүлэгч', () => triggers(show)),
    item('Холболт', () => connections(show)),
    item('Хүмүүс', () => people(show)),
    item('Лог', () => log(show)),
    item('Түлхүүр', keys),
    item('Аудит', () => audit()),
  );
  $('top').hidden = false;
  say('');
  await guard(go.home)();
}
start();
