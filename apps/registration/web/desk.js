// The desk: the tasks of somebody's groups, and one application as their role
// sees it.
import { fields } from '/portal/files/form.js';
import { api, area, base64, button, check, cells, day, dialog, fill, h, inLang, input, labelled, money, save, say, select, table, when } from './ui.js';
import { decisionOf, decisions, stateOf } from './manage.js';

const mn = (text) => inLang(text, 'mn');
const at = (id, more = '') => `/v1/work/tasks/${id}${more}`;

export async function desk(show, go, was = {}) {
  const state = select([['open', 'Хүлээж байгаа'], ['closed', 'Шийдвэрлэсэн'], ['payment', 'Төлбөр хүлээж байгаа']], was.state || 'open'); // prettier-ignore
  const mine = check(was.mine);
  const q = input(was.q, { type: 'search' });
  const { tasks } = await api(`/v1/work/tasks?${new URLSearchParams({ state: state.value, mine: mine.checked, q: q.value })}`);
  const again = () => desk(show, go, { state: state.value, mine: mine.checked, q: q.value });
  state.addEventListener('change', again);
  mine.addEventListener('change', again);
  const now = Date.now();
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Ажил'), button('Шинэчлэх', again)),
    h('form', { className: 'bar', onsubmit: again }, labelled('Төлөв', state), labelled('Дугаар, нэрээр хайх', q), labelled('Зөвхөн миний авсан', mine), h('button', { type: 'submit' }, 'Хайх')), // prettier-ignore
    table(
      ['Дугаар', 'Үйлчилгээ', 'Өргөдөл гаргагч', 'Алхам', state.value === 'open' ? 'Хугацаа' : 'Шийдвэр', 'Ажилтан'],
      tasks.map((t) =>
        cells(
          [
            button(t.number || t.application.slice(0, 8), () => go.task(t.id), 'link'),
            t.trial && ' (туршилт)',
            t.unread > 0 && h('span', { className: 'badge' }, `${t.unread} мессеж`),
          ],
          t.title,
          t.name,
          t.roleName + (t.bot ? ' (автомат)' : ''),
          t.state === 'open'
            ? h('span', { className: t.dueAt && new Date(t.dueAt) < now ? 'failed' : '' }, day(t.dueAt))
            : [decisionOf(t.state), ' ', day(t.closedAt)],
          t.operator || '',
        ),
      ),
      'Өргөдлүүд',
    ),
  );
}

const hows = { upload: 'файлаар', bring: 'эх хувийг үзүүлнэ', sign: 'энд гарын үсэг зурна' };

export async function task(show, go, id) {
  let d = await api(at(id, '?lang=mn'));
  const typed = {}; // as it was written, also when it is not right yet
  const open = d.task.state === 'open' && !d.task.bot;
  const lang = 'mn';

  const parts = h('div', {});
  const side = h('div', {});
  const drawn = []; // [fields, whether they are the role's own]
  const note = area('', { rows: 3 });
  const marks = [];

  const judged = (own) => ({
    state: { values: d.values, shown: d.shown, faults: own ? d.faults : [] },
    answers: own || d.edits ? typed : {},
    texts: d.texts,
    changed: d.changed,
  });
  const refresh = () => {
    for (const [f, own] of drawn) f.update(judged(own));
    drawSide();
  };
  const take = (next) => {
    d = next;
    refresh();
  };
  const act = async (method, more, body) => take(await api(`${at(id, more)}?lang=mn`, method, body));

  let last = Promise.resolve();
  const change = (field, value, acts) => {
    typed[field] = value;
    last = last
      .catch(() => {})
      .then(async () => {
        if (acts) await press(field, { [field]: value });
        else await act('PATCH', '', { values: { [field]: value } });
        say('Хадгаллаа.');
      });
    return last;
  };
  async function press(element, values = {}) {
    const next = await api(`${at(id, `/actions/${element}`)}?lang=mn`, 'POST', { values });
    for (const k of Object.keys(typed)) if (!(k in values)) delete typed[k];
    take(next);
    const did = next.did;
    say(did.bad || did.say?.join(' ') || '', !!did.bad);
  }
  const scan = async (image) => (await api('/v1/work/scan', 'POST', { image })).text;

  function drawParts() {
    drawn.length = 0;
    const block = (name, elements, own) => {
      const f = fields(elements, { lang, locked: !open || (!own && !d.edits), on: { change, act: press, scan }, changed: d.changed });
      drawn.push([f, own]);
      return h('section', { className: 'part' }, h('h3', {}, name), f.el);
    };
    fill(
      parts,
      d.parts.map((p) => block(mn(p.name), p.elements, false)),
      d.elements.length > 0 && block('Энэ алхамд бөглөх', d.elements, true),
    );
  }

  const give = async (document, file) => act('POST', '/documents', { document, name: file.name, type: file.type, content: await base64(file) });
  const put = (document, text) => {
    const file = h('input', { type: 'file', hidden: true, onchange: () => file.files.length && give(document, file.files[0]) });
    return [file, button(text, () => file.click())];
  };
  function papers() {
    const named = new Map(d.needs.map((n) => [n.document, mn(n.name)]));
    const files = (document) =>
      d.documents
        .filter((f) => f.document === document)
        .map((f) => [
          button(f.name, () => save(at(id, `/documents/${f.id}`), f.name), 'link'),
          ' ',
          h('small', {}, [f.number && `№ ${f.number}`, f.validUntil && `${day(f.validUntil)} хүртэл`].filter(Boolean).join(', ')),
        ]);
    const one = (n) => {
      const original = n.how.includes('bring') || n.how.includes('sign');
      const seen = check(!!n.seen, { disabled: !open, onchange: () => act('POST', `/originals/${n.document}`, { seen: seen.checked }) });
      return h(
        'li',
        {},
        h('strong', {}, mn(n.name)),
        ' ',
        h('small', {}, [n.result ? 'олгох баримт' : n.how.map((x) => hows[x]).join(', '), n.optional && 'заавал биш'].filter(Boolean).join(', ')),
        files(n.document).map((f) => h('p', {}, f)),
        !n.there && !original && !n.result && h('p', { className: 'hint' }, 'Өгөөгүй.'),
        original && labelled(n.seen ? `Эх хувийг үзсэн: ${n.seen}` : 'Эх хувийг үзсэн', seen),
        open &&
          h(
            'div',
            { className: 'row' },
            n.makes && button(files(n.document).length ? 'Дахин бэлтгэх' : 'Бэлтгэж үзэх', () => act('POST', `/results/${n.document}`)),
            (n.adds ? !n.result || n.signed || !n.makes : d.edits && n.how.includes('upload')) &&
              put(n.document, n.signed && n.makes ? 'Гарын үсэгтэйг оруулах' : 'Файл оруулах'),
          ),
      );
    };
    const rest = d.documents.filter((f) => !named.has(f.document));
    return [
      h('h3', {}, 'Баримт'),
      d.needs.length + rest.length === 0 && h('p', { className: 'hint' }, 'Баримт алга.'),
      h('ul', { className: 'papers' }, d.needs.map(one), rest.map((f) => h('li', {}, button(f.name, () => save(at(id, `/documents/${f.id}`), f.name), 'link')))), // prettier-ignore
    ];
  }

  async function tell(text) {
    text.blur();
    await api(at(id, '/messages'), 'POST', { text: text.value });
    await act('GET', '');
  }

  function cash() {
    const receipt = input('', { required: true, maxLength: 200 });
    dialog('Бэлэн төлбөр авсан', [h('p', {}, d.fees.filter((f) => f.due > 0).map((f) => `${mn(f.name)}: ${money(f.due, f.currency)}`).join(', ')), labelled('Баримтын дугаар', receipt)], async () => act('POST', '/cash', { receipt: receipt.value }), 'Бүртгэх'); // prettier-ignore
  }

  function drawMarks(box) {
    const what = [];
    const look = (all) =>
      all.forEach((e) =>
        e.type === 'block'
          ? look(e.elements || [])
          : d.shown.includes(e.id) && !['info', 'image', 'button'].includes(e.type) && what.push([`field:${e.id}`, mn(e.label)]),
      );
    d.parts.forEach((p) => look(p.elements));
    d.needs.filter((n) => !n.adds).forEach((n) => what.push([`document:${n.document}`, `${mn(n.name)} (баримт)`]));
    fill(
      box,
      marks.map((m, i) => {
        const where = select(what, m.where, { onchange: () => (m.where = where.value) });
        const text = input(m.note, { required: true, onchange: () => (m.note = text.value) });
        return h('div', { className: 'pair' }, labelled('Юуг', where), labelled('Юуг засах', text), button('Хасах', () => (marks.splice(i, 1), drawMarks(box)))); // prettier-ignore
      }),
      what.length > 0 &&
        button('Засах зүйл нэмэх', () => {
          marks.push({ where: what[0][0], note: '' });
          drawMarks(box);
        }),
    );
  }

  function decide(decision, text) {
    const words = { approved: 'Зөвшөөрөх', rejected: 'Татгалзах', sentBack: 'Буцаах' };
    return button(
      text || words[decision],
      async () => {
        await last.catch(() => {});
        const box = h('div', {});
        if (decision === 'sentBack') drawMarks(box);
        dialog(
          words[decision],
          [labelled(decision === 'approved' ? 'Тэмдэглэл (заавал биш)' : 'Шалтгаан', note, 'Өргөдөл гаргагч харна.'), box],
          async () => {
            await api(`${at(id, '/decision')}?lang=mn`, 'POST', {
              decision,
              note: note.value,
              marks: decision === 'sentBack' ? marks.map((m) => ({ [m.where.split(':')[0]]: m.where.split(':')[1], note: m.note })) : [],
            });
            await go.desk();
            say(`${d.application.number || 'Өргөдөл'}: ${decisions[decision]}.`);
          },
          words[decision],
        );
      },
      decision === 'approved' ? 'main' : 'outline',
    );
  }

  const called = (id) => {
    const look = (all) => all.map((e) => (id === e.id || id.startsWith(`${e.id}.`) ? mn(e.label) : look(e.elements || []))).find(Boolean) || '';
    return look(d.elements);
  };

  function drawSide() {
    const t = d.task;
    const writing = side.contains(document.activeElement) && document.activeElement.tagName === 'TEXTAREA';
    if (writing) return;
    const text = area('', { rows: 3, 'aria-label': 'Мессеж бичих', required: true });
    fill(
      side,
      open && [
        d.mustClaim && !t.assignee
          ? h(
              'p',
              {},
              button('Өөр дээрээ авах', () => act('POST', '/claim'), 'main'),
            )
          : [
              d.faults.length > 0 &&
                h(
                  'ul',
                  { className: 'failed' },
                  d.faults.map((f) => h('li', {}, `${called(f.field)}: ${f.message}`)),
                ),
              h(
                'div',
                { className: 'row' },
                ['approved', 'sentBack', 'rejected'].filter((x) => d.decisions.includes(x)).map((x) => decide(x)),
              ),
            ],
        h('div', { className: 'row' }, !d.mustClaim && !t.assignee && button('Өөр дээрээ авах', () => act('POST', '/claim')), t.assignee && [h('span', { className: 'hint' }, `${t.operator} авсан`), button('Буцааж тавих', () => act('POST', '/release'))]), // prettier-ignore
      ],
      papers(),
      d.fees.length > 0 && [
        h('h3', {}, 'Хураамж'),
        h('ul', {}, d.fees.map((f) => h('li', {}, `${mn(f.name)}: ${money(f.amount ?? 0, f.currency)}, `, f.paid ? 'төлсөн' : h('span', { className: 'failed' }, 'төлөөгүй')))), // prettier-ignore
        d.cash && d.fees.some((f) => f.due > 0) && button('Бэлнээр авах', cash, 'outline'),
      ],
      d.registrations.length > 0 && [h('h3', {}, 'Юунд'), h('ul', {}, d.registrations.map((r) => h('li', {}, mn(r.name), r.entity && ` · ${mn(r.entity)}`, r.basis && h('p', { className: 'hint' }, mn(r.basis)))))], // prettier-ignore
      d.links.length > 0 && [h('h3', {}, 'Холбоос'), h('ul', {}, d.links.map((l) => h('li', {}, /^https:\/\//.test(l) ? h('a', { href: l, target: '_blank', rel: 'noopener noreferrer' }, l) : l)))], // prettier-ignore
      h('h3', {}, 'Явц'),
      h('ol', { className: 'history' }, d.history.map((p) => h('li', { className: p.state }, h('strong', {}, p.role), ` · ${decisions[p.state]} · ${when(p.closedAt || p.from)}`, p.note && h('p', {}, p.note)))), // prettier-ignore
      (d.messages.length > 0 || d.mayWrite) && [
        h('h3', {}, 'Мессеж'),
        h('ol', { className: 'messages' }, d.messages.map((m) => h('li', { className: m.fromApplicant ? '' : 'mine' }, h('p', { className: 'hint' }, `${m.fromApplicant ? 'Өргөдөл гаргагч' : m.author} · ${when(m.createdAt)}`), h('p', {}, m.text)))), // prettier-ignore
        d.mayWrite && h('form', { onsubmit: () => tell(text) }, text, h('button', { type: 'submit', className: 'outline' }, 'Илгээх')), // prettier-ignore
      ],
    );
  }

  const facts = [
    ['Өргөдөл гаргагч', d.applicant],
    ['Алхам', d.task.roleName],
    ['Төлөв', open ? stateOf(d.application.state) : decisionOf(d.task.state)],
    ['Илгээсэн', when(d.application.sentAt)],
    ['Хугацаа', when(d.task.dueAt)],
  ];
  show(
    button('Бүх ажил', () => go.desk(), 'link'),
    h('h2', {}, mn(d.application.title), ' ', h('small', {}, d.application.number || '', d.task.trial && ' туршилт')),
    h('dl', { className: 'facts' }, facts.map(([k, v]) => v && h('div', {}, h('dt', {}, k), h('dd', {}, v)))), // prettier-ignore
    h('div', { className: 'desk' }, parts, side),
  );
  drawParts();
  refresh();
  if (d.messages.some((m) => m.fromApplicant && !m.readAt)) api(at(id, '/messages/read'), 'POST').catch(() => {});
}
