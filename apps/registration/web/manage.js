// What those in charge see: where applications are, what is late or stuck, the
// figures, and who did what.
import { api, button, cells, h, input, inLang, labelled, money, pill, say, select, sure, table, when } from './ui.js';

export const states = { draft: 'ноорог', pending: 'шийдвэрлэж байна', payment: 'төлбөр хүлээж байна', sentBack: 'засвар хүлээж байна', approved: 'зөвшөөрсөн', rejected: 'татгалзсан', late: 'хугацаа хэтэрсэн', stuck: 'гацсан' }; // prettier-ignore
export const decisions = { open: 'нээлттэй', approved: 'зөвшөөрсөн', rejected: 'татгалзсан', sentBack: 'буцаасан', cancelled: 'хэрэггүй болсон' };
const tones = { pending: 'going', open: 'going', payment: 'paused', sentBack: 'paused', approved: 'good', rejected: 'bad', late: 'bad', stuck: 'bad' };
export const stateOf = (state) => pill(states[state] || state, tones[state]);
export const decisionOf = (state) => pill(decisions[state] || state, tones[state]);

export async function overview(show, go) {
  const o = await api('/v1/overview');
  const count = (text, n, state) =>
    h(
      'div',
      { className: n > 0 && (state === 'late' || state === 'stuck') ? 'now' : '' },
      h('dt', {}, text),
      h(
        'dd',
        {},
        button(String(n), () => go.applications({ state }), 'link'),
      ),
    );
  show(
    h('h2', {}, 'Тойм'),
    h(
      'dl',
      { className: 'numbers' },
      count('Шийдвэрлэж байна', o.pending, 'pending'),
      count('Хугацаа хэтэрсэн', o.late, 'late'),
      count('Гацсан', o.stuck, 'stuck'),
      count('Засвар хүлээж байна', o.sentBack, 'sentBack'),
      count('Төлбөр хүлээж байна', o.payment, 'payment'),
    ),
    h('h3', {}, 'Аль алхам дээр хуримтлагдсан бэ'),
    table(
      ['Үйлчилгээ', 'Алхам', 'Нээлттэй', 'Хэтэрсэн', 'Хамгийн удсан нь'],
      o.roles.map((r) => cells(r.service, r.role + (r.bot ? ' (автомат)' : ''), r.open, r.late, when(r.oldest))),
      'Алхмууд',
    ),
  );
}

export async function applications(show, go, was = {}, from = 0) {
  const { services } = await api('/v1/services');
  const service = select([['', 'Бүх үйлчилгээ'], ...services.map((s) => [s.key, inLang(s.name, 'mn')])], was.service || '');
  const state = select([['', 'Бүх төлөв'], ...Object.entries(states)], was.state || '');
  const q = input(was.q, { type: 'search' });
  const query = new URLSearchParams({ service: service.value, state: state.value, q: q.value, from });
  const { applications: all, more } = await api(`/v1/applications?${query}`);
  const again = (start = 0) => applications(show, go, { service: service.value, state: state.value, q: q.value }, start);
  show(
    h('h2', {}, 'Өргөдөл'),
    h('form', { className: 'bar', onsubmit: () => again() }, labelled('Үйлчилгээ', service), labelled('Төлөв', state), labelled('Дугаар', q), h('button', { type: 'submit' }, 'Харах')), // prettier-ignore
    table(
      ['Дугаар', 'Үйлчилгээ', 'Төлөв', 'Илгээсэн', 'Дуусгах ёстой', 'Дууссан'],
      all.map((a) =>
        cells(
          button(a.number || a.id.slice(0, 8), () => application(show, go, a.id), 'link'),
          a.title,
          stateOf(a.state),
          when(a.sentAt),
          when(a.dueAt),
          when(a.endedAt),
        ),
      ),
      'Өргөдлүүд',
    ),
    h('div', { className: 'row' }, from > 0 && button('Өмнөх 100', () => again(Math.max(0, from - 100))), more && button('Дараагийн 100', () => again(from + 100))), // prettier-ignore
  );
}

export async function application(show, go, id) {
  const a = await api(`/v1/applications/${id}`);
  const again = () => application(show, go, id);
  const facts = [
    ['Төлөв', stateOf(a.application.state)],
    ['Хувилбар', a.version || 'туршилт'],
    ['Хаанаас', a.application.client],
    ['Илгээсэн', when(a.application.sentAt)],
    ['Дуусгах ёстой', when(a.application.dueAt)],
    ['Дууссан', when(a.application.endedAt)],
  ];
  show(
    button('Бүх өргөдөл', () => go.applications(), 'link'),
    h('div', { className: 'row' }, h('h2', {}, a.application.title, ' ', h('small', {}, a.application.number || 'ноорог')), button('Шинэчлэх', again)),
    h('dl', { className: 'facts' }, facts.map(([k, v]) => v && h('div', {}, h('dt', {}, k), h('dd', {}, v)))), // prettier-ignore
    h('p', { className: 'hint' }, 'Өргөдөлд бичсэнийг зөвхөн шийдвэрлэх ажилтан харна.'),
    h('h3', {}, 'Алхам'),
    table(
      ['Алхам', 'Шийдвэр', 'Ажилтан', 'Ирсэн', 'Хугацаа', 'Дууссан', ''],
      a.tasks.map((t) =>
        cells(
          t.roleName + (t.bot ? ' (автомат)' : ''),
          [decisionOf(t.state), t.problem && h('p', { className: 'failed' }, t.problem)],
          t.operator || t.groups.join(', '),
          when(t.createdAt),
          when(t.dueAt),
          when(t.closedAt),
          t.bot &&
            t.state === 'open' &&
            !t.nextAt &&
            button('Дахин оролдох', async () => {
              await api(`/v1/tasks/${t.id}/retry`, 'POST');
              await again();
              say('Дахин оролдож байна.');
            }),
        ),
      ),
      'Алхмууд',
    ),
    a.payments.length > 0 && [
      h('h3', {}, 'Төлбөр'),
      table(
        ['Дүн', 'Арга', 'Төлөв', 'Дугаар', 'Төлсөн'],
        a.payments.map((p) => cells(money(p.amount, p.currency), methods[p.method] || p.method, payments[p.state] || p.state, p.reference, when(p.paidAt))),
        'Төлбөрүүд',
      ),
    ],
    a.results.length > 0 && [
      h('h3', {}, 'Олгосон'),
      table(
        ['Баримт', 'Дугаар', 'Шалгах код', 'Олгосон', ''],
        a.results.map((d) =>
          cells(
            d.document,
            d.number,
            d.code,
            when(d.handedAt),
            d.revokedAt
              ? `хүчингүй болгосон ${when(d.revokedAt)}`
              : sure('Хүчингүй болгох', async () => {
                  await api(`/v1/applications/${id}/results/${d.id}/revoke`, 'POST');
                  await again();
                }),
          ),
        ),
        'Олгосон баримт',
      ),
    ],
    h('h3', {}, 'Түүх'),
    lines(a.log),
  );
}
const methods = { online: 'онлайн', cash: 'ажилтан дээр' };
const payments = { waiting: 'хүлээж байна', paid: 'төлсөн', failed: 'бүтээгүй' };

const actions = {
  sent: 'илгээсэн',
  approved: 'зөвшөөрөгдсөн',
  rejected: 'татгалзсан',
  sentBack: 'засуулахаар буцсан',
  payment: 'төлбөр хүлээсэн',
  begun: 'өргөдөл эхлүүлсэн', deleted: 'ноорог устгасан', 'looked at': 'ажилтан үзсэн', claimed: 'ажилтан авсан', released: 'ажилтан тавьсан', 'values changed': 'мэдээлэл өөрчилсөн', 'document added': 'баримт нэмсэн', 'document removed': 'баримт хассан', 'document read': 'баримт үзсэн', 'original seen': 'эх хувийг үзсэн', 'role approved': 'зөвшөөрсөн', 'role rejected': 'татгалзсан', 'role sentBack': 'буцаасан', 'payment waiting': 'нэхэмжлэх үүсгэсэн', 'payment paid': 'төлсөн', 'payment failed': 'төлбөр бүтээгүй', 'result made': 'гэрчилгээ бэлтгэсэн', 'result given': 'гэрчилгээ олгосон', 'result revoked': 'гэрчилгээг хүчингүй болгосон', message: 'мессеж бичсэн', 'bot retried': 'автомат алхмыг дахин оролдсон', 'bot stuck': 'автомат алхам гацсан', 'application pending': 'илгээсэн', 'application sentBack': 'засуулахаар буцсан', 'application payment': 'төлбөр хүлээсэн', 'application approved': 'зөвшөөрөгдсөн', 'application rejected': 'татгалзсан',
}; // prettier-ignore
const lines = (all) =>
  table(
    ['Хэзээ', 'Үйлдэл', 'Хэн', 'Дэлгэрэнгүй'],
    all.map((l) =>
      cells(
        when(l.at),
        actions[l.action] || l.action,
        [l.person || l.actor, l.affiliation && ` (${l.affiliation})`],
        Object.entries(l.detail || {})
          .filter(([k, v]) => v !== '' && v !== null && !['task', 'message', 'payment', 'fromApplicant'].includes(k))
          .map(([k, v]) => `${k}: ${Array.isArray(v) ? v.join(', ') : v}`)
          .join(' · '),
      ),
    ),
    'Лог',
  );

export async function log(show, was = {}) {
  const service = input(was.service);
  const person = input(was.person);
  const ask = async (before) => (await api(`/v1/log?${new URLSearchParams({ service: service.value, person: person.value, ...(before && { before }) })}`)).log;
  const box = h('div', {});
  const draw = async (all) => {
    const more = all.length > 0 && all.length % 100 === 0;
    box.replaceChildren(
      lines(all),
      more ? button('Өмнөхийг харах', async () => draw([...all, ...(await ask(all.at(-1).id))])) : '', // prettier-ignore
    );
  };
  await draw(await ask());
  show(
    h('h2', {}, 'Лог'),
    h('p', { className: 'hint' }, 'Өргөдөл дээр хийсэн бүх үйлдэл. Хувийн мэдээллийн утгыг бичихгүй, зөвхөн юунд хүрснийг бичнэ.'),
    h('form', { className: 'bar', onsubmit: async () => draw(await ask()) }, labelled('Үйлчилгээний код', service), labelled('Хэн', person), h('button', { type: 'submit' }, 'Хайх')), // prettier-ignore
    box,
  );
}

const some = (n, digits = 1) => (n === null ? '' : n.toFixed(digits));

export async function statistics(show, was = {}) {
  const { services } = await api('/v1/services');
  const service = select([['', 'Бүх үйлчилгээ'], ...services.map((s) => [s.key, inLang(s.name, 'mn')])], was.service || '');
  const names = new Map(services.map((s) => [s.key, inLang(s.name, 'mn')]));
  const s = await api(`/v1/statistics?${new URLSearchParams({ service: service.value, ...(was.from && { from: was.from, to: was.to }) })}`);
  const from = input(s.from, { type: 'date', required: true });
  const to = input(s.to, { type: 'date', required: true });
  show(
    h('h2', {}, 'Статистик'),
    h('form', { className: 'bar', onsubmit: () => statistics(show, { service: service.value, from: from.value, to: to.value }) }, labelled('Үйлчилгээ', service), labelled('Эхлэх', from), labelled('Дуусах', to), h('button', { type: 'submit' }, 'Харах')), // prettier-ignore
    h('h3', {}, 'Үйлчилгээ'),
    table(
      ['Үйлчилгээ', 'Илгээсэн', 'Зөвшөөрсөн', 'Татгалзсан', 'Буцааж байсан', 'Хэтэрсэн', 'Дундаж хоног'],
      s.services.map((x) => cells(names.get(x.service) || x.service, x.sent, x.approved, x.rejected, x.sentBack, x.late, some(x.days))),
      'Үйлчилгээгээр',
    ),
    h('h3', {}, 'Ажилтан'),
    table(
      ['Үйлчилгээ', 'Алхам', 'Ажилтан', 'Шийдвэрлэсэн', 'Зөвшөөрсөн', 'Татгалзсан', 'Буцаасан', 'Дундаж цаг'],
      s.roles.map((x) => cells(names.get(x.service) || x.service, x.role, x.operator || 'автомат', x.done, x.approved, x.rejected, x.sentBack, some(x.hours))),
      'Ажилтнаар',
    ),
    h('h3', {}, 'Хураамж'),
    table(
      ['Үйлчилгээ', 'Бүртгэл', 'Арга', 'Дүн', 'Төлбөр'],
      s.fees.map((x) => cells(names.get(x.service) || x.service, x.registration, methods[x.method] || x.method, money(x.amount, x.currency), x.payments)),
      'Хураамжаар',
    ),
    h('h3', {}, 'Өдөр'),
    table(
      ['Өдөр', 'Илгээсэн', 'Шийдвэрлэсэн'],
      s.days.map((x) => cells(x.day, x.sent, x.decided)),
      'Өдрөөр',
    ),
  );
}
