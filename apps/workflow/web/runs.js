// What runs: how everything is doing, each instance with its picture, and the
// tasks that wait for people.
import { api, area, button, cells, check, dialog, h, input, labelled, named, pill, say, select, sure, table, when } from './ui.js';
import { arrange, draw, isActivity, title } from './diagram.js';

export const states = { running: 'явж байна', suspended: 'түр зогссон', failed: 'гацсан', completed: 'дууссан', stopped: 'зогсоосон' };
const tones = { running: 'going', suspended: 'paused', failed: 'bad', completed: 'good' };
const stateOf = (i) => pill(i.state === 'failed' && i.ended ? 'алдаагаар дууссан' : states[i.state], tones[i.state]);

const actions = {
  started: 'эхэлсэн',
  entered: 'орсон',
  left: 'гарсан',
  loop: 'давталт эхэлсэн',
  decided: 'дүрмээр шийдсэн',
  escalated: 'дээш мэдэгдсэн',
  undone: 'буцаасан',
  'condition failed': 'нөхцөлийг шалгаж чадаагүй',
  done: 'хүн гүйцэтгэсэн',
  claimed: 'хүн авсан',
  released: 'буцааж өгсөн',
  error: 'алдааг барьсан',
  failed: 'алдаа гарсан',
  stuck: 'гацсан',
  interrupted: 'тасалсан',
  retried: 'дахин оролдсон',
  skipped: 'алгассан',
  suspended: 'түр зогсоосон',
  resumed: 'үргэлжлүүлсэн',
  completed: 'дууссан',
  stopped: 'зогсоосон',
  'looked at': 'админ үзсэн',
  'values changed': 'утга өөрчилсөн',
  'not started': 'эхэлж чадаагүй',
  'process.saved': 'ноорог хадгалсан',
  'process.published': 'нийтэлсэн',
  'process.configured': 'тохиргоо өөрчилсөн',
  'process.deleted': 'устгасан',
  'trigger.saved': 'эхлүүлэгч хадгалсан',
  'trigger.deleted': 'эхлүүлэгч устгасан',
  'connection.saved': 'холболт хадгалсан',
  'connection.deleted': 'холболт устгасан',
};

const waitsFor = {
  join: 'бусад замыг хүлээж байна',
  wait: 'үйл явдал хүлээж байна',
  task: 'хүн хүлээж байна',
  call: 'систем дуудаж байна',
  child: 'өөр процесс хүлээж байна',
  scope: 'дотор нь явж байна',
  undo: 'хийснийг буцааж байна',
  repair: 'гацсан',
};

const lasted = (seconds) => {
  if (seconds < 60) return `${Math.round(seconds * 10) / 10} сек`;
  if (seconds < 3600) return `${Math.round(seconds / 6) / 10} мин`;
  if (seconds < 86400) return `${Math.round(seconds / 360) / 10} цаг`;
  return `${Math.round(seconds / 8640) / 10} хоног`;
};

export async function overview(show, go) {
  const o = await api('/v1/overview');
  const number = (text, n, state, waits) =>
    h(
      'div',
      { className: waits && n > 0 ? 'now' : '' },
      h('dt', {}, text),
      h('dd', {}, state ? button(String(n), () => go.instances({ state }), 'link') : String(n)),
    );
  show(
    h('h2', {}, 'Тойм'),
    h(
      'p',
      { className: o.healthy ? 'hint' : 'failed' },
      o.healthy
        ? 'Хугацаа хоцорсон ажил, цаг алга.'
        : `Хугацаанаасаа 5 минутаас их хоцорсон: ${o.lateJobs} ажил, ${o.lateTimers} цаг. Блок ажиллаж байгааг, дуудаж буй систем хариулж байгааг шалгана уу.`,
    ),
    h(
      'dl',
      { className: 'numbers' },
      number('Явж байна', o.running, 'running'),
      number('Гацсан', o.failed, 'failed', true),
      number('Түр зогссон', o.suspended, 'suspended'),
      number('Дууссан', o.completed, 'completed'),
      number('Нээлттэй даалгавар', o.openTasks),
      number('Хугацаа хэтэрсэн', o.lateTasks, '', true),
      number('Хүлээгдэж буй ажил', o.jobs),
    ),
    o.failedTriggers > 0 && h('p', { className: 'failed' }, `${o.failedTriggers} эхлүүлэгч сүүлийн удаад процессоо эхлүүлж чадаагүй.`),
    h('h3', {}, 'Процессоор'),
    table(
      ['Процесс', 'Нийт', 'Нээлттэй', 'Гацсан', 'Дундаж хугацаа'],
      o.processes.map((p) =>
        cells(
          button(p.name, () => go.instances({ process: p.key }), 'link'),
          p.all,
          p.open,
          p.failed,
          p.averageSeconds ? lasted(p.averageSeconds) : '',
        ),
      ),
      'Процессоор',
    ),
    h('h3', {}, 'Сүүлийн 14 хоног'),
    table(
      ['Өдөр', 'Эхэлсэн', 'Дууссан', 'Гацсан'],
      o.days.toReversed().map((d) => cells(d.day, d.started, d.completed, d.failed)),
      'Сүүлийн 14 хоног',
    ),
  );
}

export async function instances(show, go, { state = '', process = '' } = {}) {
  const { processes } = await api('/v1/processes');
  const which = select([['', 'Бүх процесс'], ...processes.map((p) => [p.key, p.name])], process);
  const how = select([['', 'Бүх төлөв'], ...Object.entries(states)], state);
  const list = h('div', {});
  const called = new Map(processes.map((p) => [p.key, p.name]));
  async function load(before) {
    const q = new URLSearchParams({ limit: 50 });
    if (which.value) q.set('processId', which.value);
    if (how.value) q.set('state', how.value);
    if (before) q.set('before', before);
    const { count, instances: all } = await api(`/v1/instances?${q}`);
    list.replaceChildren(
      table(
        ['Процесс', 'Төлөв', 'Эхэлсэн', 'Өөрчлөгдсөн', 'Алдаа'],
        all.map((i) =>
          cells(
            button(called.get(i.process) || i.process, () => go.instance(i.id), 'link'),
            stateOf(i),
            when(i.initTime),
            when(i.lastChangeTime),
            i.error || '',
          ),
        ),
        before ? 'Өмнөх нь' : `Нийт ${count}`,
      ),
      all.length === 50 ? button('Өмнөхийг харах', () => load(all.at(-1).initTime)) : '',
    );
  }
  which.addEventListener('change', () => load());
  how.addEventListener('change', () => load());
  show(h('h2', {}, 'Явц'), h('form', { className: 'bar' }, labelled('Процесс', which), labelled('Төлөв', how)), list);
  await load();
}

export async function instance(show, go, id) {
  const o = await api(`/v1/instances/${id}`);
  const i = o.instance;
  const at = `/v1/instances/${id}`;
  const again = () => instance(show, go, id);
  const act = (path, body) => async () => {
    await api(at + path, 'POST', body);
    await again();
  };
  const byID = new Map(o.model.nodes.map((n) => [n.id, n]));
  const called = (e) => (byID.has(e) ? title(byID.get(e)) : e);
  const passed = new Map();
  // An activity is passed when it was left, and anything else once it was entered.
  for (const l of o.log) {
    const n = byID.get(l.element);
    if (n && l.action === (isActivity(n) ? 'left' : 'entered')) passed.set(n.id, (passed.get(n.id) || 0) + 1);
  }
  const here = Map.groupBy(o.places, (p) => p.element);
  const look = (x) => {
    const now = here.get(x.id);
    if (now) {
      const stuck = now.some((p) => p.for === 'repair');
      return { class: stuck ? 'stuck here' : 'here', badge: stuck ? '!' : String(now.length), note: stuck ? 'гацсан' : 'одоо энд байна' };
    }
    return passed.has(x.id) ? { class: 'done', note: `${passed.get(x.id)} удаа өнгөрсөн` } : {};
  };
  const values = area(JSON.stringify(i.values, null, 2), { rows: 12, readOnly: i.ended });
  const canvas = h('div', { className: 'canvas picture', role: 'region', 'aria-label': 'Процессын явц', tabIndex: 0 });
  canvas.append(draw(arrange(o.model), { look }));
  show(
    button('Бүх явц', () => go.instances(), 'link'),
    h('h2', {}, o.model.name, ' ', h('small', {}, stateOf(i), ` ${i.version}-р хувилбар`)),
    i.error && h('p', { className: 'failed' }, i.error),
    h(
      'dl',
      { className: 'facts' },
      [
        ['Эхэлсэн', when(i.initTime)],
        ['Дууссан', when(i.endTime)],
        ['Хэн эхлүүлсэн', o.startedAs || o.startedBy],
        ['Дугаар', i.id],
      ].map(([k, v]) => v && h('div', {}, h('dt', {}, k), h('dd', {}, v))),
      o.parent &&
        h(
          'div',
          {},
          h('dt', {}, 'Дуудсан процесс'),
          h(
            'dd',
            {},
            button('Нээх', () => go.instance(o.parent), 'link'),
          ),
        ),
    ),
    !i.ended &&
      h(
        'div',
        { className: 'row' },
        button('Шинэчлэх', again),
        i.suspended ? button('Үргэлжлүүлэх', act('/resume')) : button('Түр зогсоох', act('/suspend')),
        sure('Бүрмөсөн зогсоох', async () => {
          await api(`/instances/${id}/stop`, 'POST');
          await again();
        }),
      ),
    canvas,
    h('p', { className: 'hint' }, 'Тоотой нь одоо зогсож байгаа газар, ! тэмдэгтэй нь гацсан, өнгөтэй нь өнгөрсөн алхам.'),
    o.places.length > 0 && [
      h('h3', {}, 'Одоо хаана байна'),
      table(
        ['Алхам', 'Юу хүлээж байна', 'Хэзээ', ''],
        o.places.map((p) =>
          cells(
            called(p.element),
            [waitsFor[p.for], p.waits?.join(', '), p.error].filter(Boolean).join(': '),
            when(p.due),
            p.for === 'repair' && [button('Дахин оролдох', act('/retry', { token: p.token })), sure('Алгасах', act('/retry', { token: p.token, skip: true }))],
          ),
        ),
        'Одоо хаана байна',
      ),
    ],
    o.children.length > 0 && [
      h('h3', {}, 'Дуудсан процессууд'),
      table(
        ['Процесс', 'Төлөв', 'Эхэлсэн'],
        o.children.map((c) =>
          cells(
            button(c.process, () => go.instance(c.id), 'link'),
            stateOf(c),
            when(c.initTime),
          ),
        ),
        'Дуудсан процессууд',
      ),
    ],
    h('h3', {}, 'Утга'),
    h('form', {}, labelled('Процессын утга (JSON)', values, 'Утгыг үзсэн болон өөрчилснийг лог бүртгэнэ.')),
    !i.ended &&
      button('Утгыг хадгалах', async () => {
        const now = named(values.value, 'Утга');
        for (const k of Object.keys(i.values)) if (!(k in now)) now[k] = null;
        await api(`${at}/values`, 'PUT', { values: now });
        await again();
        say('Хадгаллаа.');
      }),
    h('h3', {}, 'Юу болсон'),
    logTable(o.log, called),
  );
}

const detail = (d) =>
  d.code ||
  (d.rule && `${d.rule}-р дүрэм`) ||
  d.names?.join(', ') ||
  (d.rounds !== undefined ? `${d.rounds} удаа` : '') ||
  (d.version ? `${d.version}-р хувилбар` : '');
const logTable = (log, called) =>
  table(
    ['Хэзээ', 'Алхам', 'Юу болсон', 'Хэн', 'Нэмэлт'],
    log.map((l) =>
      cells(
        when(l.at),
        called ? called(l.element) : [l.process, l.element].filter(Boolean).join(' · '),
        actions[l.action] || l.action,
        l.person || { engine: 'блок өөрөө', timer: 'цаг', process: 'өөр процесс' }[l.actor] || l.actor,
        detail(l.detail),
      ),
    ),
    'Юу болсон',
  );

export async function log(show) {
  const process = input('');
  const person = input('');
  const list = h('div', {});
  async function load(before) {
    const q = new URLSearchParams();
    for (const [k, c] of Object.entries({ process, person })) if (c.value) q.set(k, c.value);
    if (before) q.set('before', before);
    const { log: all } = await api(`/v1/log?${q}`);
    list.replaceChildren(logTable(all), all.length === 100 ? button('Өмнөхийг харах', () => load(all.at(-1).id)) : '');
  }
  show(
    h('h2', {}, 'Лог'),
    h(
      'form',
      { className: 'bar', onsubmit: () => load() },
      labelled('Процессын код', process),
      labelled('Хүн', person),
      h('button', { type: 'submit' }, 'Шүүх'),
    ),
    list,
  );
  await load();
}

// form asks for the values of fields.
export function form(fields, known = {}) {
  const all = fields.map((f) => {
    const value = known[f.name];
    const label = (f.title || f.name) + (f.required ? ' *' : '');
    let c;
    if (f.type === 'choice') c = select([['', 'Сонгоно уу'], ...f.options.map((o) => [o, o])], value || '');
    else if (f.type === 'yes-no')
      c = f.required ? select([['', 'Сонгоно уу'], ['true', 'Тийм'], ['false', 'Үгүй']], String(value ?? '')) : check(value); // prettier-ignore
    else c = input(value ?? '', { type: f.type === 'date' ? 'date' : 'text', inputMode: f.type === 'number' ? 'decimal' : '' });
    const read = () => {
      if (c.type === 'checkbox') return c.checked;
      const text = c.value.trim();
      if (!text) {
        if (f.required) throw new Error(`${f.title || f.name}: заавал бөглөнө.`);
        return undefined;
      }
      if (f.type === 'yes-no') return text === 'true';
      if (f.type !== 'number') return text;
      const n = Number(text.replace(',', '.'));
      if (Number.isNaN(n)) throw new Error(`${f.title || f.name}: тоо байна.`);
      return n;
    };
    return [f.name, labelled(label, c), read];
  });
  return { el: all.map(([, el]) => el), value: () => Object.fromEntries(all.map(([name, , read]) => [name, read()]).filter(([, v]) => v !== undefined)) };
}

export async function tasks(show, go, closed = false) {
  const { tasks: all } = await api(`/v1/tasks${closed ? '?closed=true' : ''}`);
  const done = check(closed);
  done.addEventListener('change', () => tasks(show, go, done.checked).catch((e) => say(e.message, true)));
  show(
    h('h2', {}, 'Даалгавар'),
    h('p', { className: 'hint' }, 'Админ бүх даалгаврыг харна. Ажилтнууд өөрсдийн системээсээ зөвхөн өөрийн болон бүлгийнхээ даалгаврыг авна.'),
    labelled('Хаагдсаныг харуулах', done),
    table(
      ['Даалгавар', 'Процесс', 'Хэнд', 'Хугацаа', closed ? 'Хаасан' : 'Үүссэн', ''],
      all.map((t) =>
        cells(
          closed ? t.name : button(t.name, () => answer(t.id, () => tasks(show, go)), 'link'),
          t.process,
          t.assignee || t.groups.join(', ') || 'хэн ч',
          [when(t.dueAt), !closed && t.dueAt && new Date(t.dueAt) < new Date() ? '(хэтэрсэн)' : ''].join(' '),
          closed ? `${when(t.closedAt)} ${t.outcome === 'done' ? t.closedBy : 'процесс цуцалсан'}` : when(t.createdAt),
          button('Явц', () => go.instance(t.instance)),
        ),
      ),
      'Даалгавар',
    ),
  );
}

async function answer(id, then) {
  const t = await api(`/v1/tasks/${id}`);
  const f = form(t.fields, t.values || {});
  const shows = Object.entries(t.shows || {});
  dialog(
    t.name,
    [
      shows.length > 0 && h('dl', { className: 'facts' }, shows.map(([k, v]) => h('div', {}, h('dt', {}, k), h('dd', {}, typeof v === 'string' ? v : JSON.stringify(v))))), // prettier-ignore
      f.el,
      !t.fields.length && h('p', {}, 'Бөглөх зүйл алга. Хийсэн бол гүйцэтгэснээ тэмдэглэнэ.'),
    ],
    async () => {
      await api(`/v1/tasks/${id}/complete`, 'POST', { values: f.value() });
      await then();
      say('Гүйцэтгэлээ.');
    },
    'Гүйцэтгэсэн',
  );
}

// begin starts a process by hand.
export function begin(p, go) {
  const start = p.draft.nodes.find((n) => n.type === 'startEvent' && !n.parent && !n.event);
  if (!start) throw new Error('Энэ процесс зөвхөн мессежээр эсвэл цагаар эхэлдэг.');
  const f = form(start.fields || []);
  const other = 'Өөр утга';
  // The browser says it at the field, and does not send the form.
  const more = area('', {
    rows: 4,
    oninput() {
      more.setCustomValidity('');
      try {
        named(more.value, other);
      } catch (e) {
        more.setCustomValidity(e.message);
      }
    },
  });
  dialog(
    `Эхлүүлэх: ${p.name}`,
    [f.el, labelled(`${other} (JSON)`, more, 'Заавал биш. Жишээ нь: {"amount": 1000}')],
    async () => {
      const i = await api(`/processes/${encodeURIComponent(p.key)}/start`, 'POST', { values: { ...named(more.value, other), ...f.value() } });
      await go.instance(i.id);
    },
    'Эхлүүлэх',
  );
}
