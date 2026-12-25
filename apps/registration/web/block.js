// The page inside the platform. Administrators make services and watch them;
// every other member of the workspace sees only the desk, with the tasks of
// their groups. The shell hands the page a launch token over the app bridge
// (/app-sdk.js, docs/APPS.md), and every call carries it.
import { $, api, button, cells, dialog, fill, guard, h, input, labelled, leave, many, say, sure, table, useToken, when } from './ui.js';
import { open as openService, services } from './designer.js';
import { desk, task } from './desk.js';
import { application, applications, log, overview, statistics } from './manage.js';
import { catalogs, connections, institutions, people, settings } from './settings.js';

let permissions = [];

const show = (...what) => fill($('view'), ...what);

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
  async (...a) => {
    await leave();
    mark(section);
    return fn(...a);
  };
const go = {
  home: under('Тойм', () => overview(show, go)),
  applications: under('Өргөдөл', (which) => applications(show, go, which)),
  application: under('Өргөдөл', (id) => application(show, go, id)),
  desk: under('Ажил', (which) => desk(show, go, which)),
  task: under('Ажил', (id) => task(show, go, id)),
  services: under('Үйлчилгээ', () => services(show, go)),
  service: under('Үйлчилгээ', (key, tab) => openService(show, go, key, tab)),
};

const rights = {
  'registration.design': 'Үйлчилгээ зохион бүтээх, нийтлэх',
  'registration.apply': 'Иргэний өмнөөс өргөдөл гаргах (өөр портал)',
  'registration.process': 'Ажилтны өмнөөс шийдвэрлэх (өөр систем)',
  'registration.manage': 'Явцыг хянах, тохируулах',
  'registration.people': 'Хүн, бүлэг шинэчлэх (SCIM)',
  'registration.statistics': 'Статистик унших',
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
      h('p', { className: 'hint' }, 'Түлхүүр, хүн, үйлчилгээ, тохиргоотой холбоотой үйлдэл. Өргөдлийн түүх нь Лог хэсэгт бий.'),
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
        say('');
        await under(text, fn)();
      },
      'link',
    );
  let admin = true;
  try {
    await api('/v1/overview');
  } catch (e) {
    if (e.code !== 'FORBIDDEN') {
      say(e.message, true);
      return;
    }
    admin = false;
  }
  if (admin) {
    $('top').append(
      item('Тойм', () => overview(show, go)),
      item('Ажил', () => desk(show, go)),
      item('Өргөдөл', () => applications(show, go)),
      item('Үйлчилгээ', () => services(show, go)),
      item('Статистик', () => statistics(show)),
      button(SETUP, () => $('side').firstChild.click(), 'link'),
    );
    $('side').append(
      item('Нэвтрэлт, төлбөр', () => settings(show)),
      item('Жагсаалт', () => catalogs(show)),
      item('Байгууллага', () => institutions(show)),
      item('Холболт', () => connections(show)),
      item('Хүмүүс', () => people(show)),
      item('Лог', () => log(show)),
      item('Түлхүүр', keys),
      item('Аудит', () => audit()),
    );
  }
  $('top').hidden = !admin;
  say('');
  await guard(admin ? go.home : go.desk)();
}
start();
