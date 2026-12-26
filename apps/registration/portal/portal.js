// The portal where people apply: services, their applications and their papers.
import { button, day, fill, h, inLang, money, pill, when, whenWrong } from './dom.js';
import { answered, wizard } from './form.js';
import { keepLanguage, readLanguage, words } from './words.js';

const lang = readLanguage();
const w = words(lang);
document.documentElement.lang = lang;
document.title = w.title;

const $ = (id) => document.getElementById(id);
const say = (text, failed = false) => {
  $('status').textContent = text;
  $('status').classList.toggle('failed', failed);
};
whenWrong((e) => say(e.message, true));

class Problem extends Error {
  constructor(message, code) {
    super(message);
    this.code = code;
  }
}

let me = { signedIn: false };
async function ask(method, path, body) {
  let res;
  try {
    res = await fetch(`/portal/api${path}${path.includes('?') ? '&' : '?'}lang=${lang}`, {
      method,
      headers: { 'Content-Type': 'application/json', 'X-Registration-Portal': '1' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new Problem(w.offline);
  }
  if (res.ok) return res;
  if (res.status === 401) {
    me.signedIn = false;
    top();
    throw new Problem(w.signedOut);
  }
  const said = await res.json().catch(() => ({}));
  throw new Problem(w.problems[said.code] || (res.status === 400 && said.error) || w.failed, said.code);
}
const api = async (method, path, body) => {
  const res = await ask(method, path, body);
  return res.status === 204 ? null : res.json();
};
async function download(path, name) {
  const url = URL.createObjectURL(await (await ask('GET', path)).blob());
  h('a', { href: url, download: name }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

const signIn = (service) => location.assign(`/portal/signin?lang=${lang}${service ? `&service=${encodeURIComponent(service)}` : ''}`);
const link = (href, text, current) => h('a', { href, 'aria-current': current ? 'page' : null }, text);

function top() {
  const at = location.hash;
  $('top').replaceChildren(
    link('#/', w.title),
    h(
      'nav',
      { 'aria-label': w.menu },
      link('#/', w.home, at === '' || at === '#/'),
      link('#/services', w.services, at.startsWith('#/service')),
      me.signedIn && [link('#/applications', w.mine, at.startsWith('#/application')), link('#/documents', w.papers, at === '#/documents')],
      link('/verify', w.check),
    ),
    h(
      'div',
      { className: 'row' },
      me.signedIn && [
        h('span', { className: 'who' }, me.name || ''),
        button(w.signOut, async () => {
          const out = await api('POST', '/signout');
          // Where people sign in remembers them too; it sends them back here.
          if (out?.goto) return location.assign(out.goto);
          me.signedIn = false;
          location.hash = '#/';
          await route();
        }),
      ],
      !me.signedIn && me.signIn && button(w.signIn, () => signIn(), 'main'),
      button(w.language, () => {
        keepLanguage(lang === 'mn' ? 'en' : 'mn');
        location.assign(`/portal${location.hash}`);
        location.reload();
      }),
    ),
  );
}
const show = (...what) => fill($('view'), ...what);

// band is the head of a page: what it is, across the whole width.
const band = (title, ...inside) => h('div', { className: 'band' }, h('div', {}, h('h1', {}, title), inside));
const sheet = (title, ...inside) => h('section', { className: 'sheet' }, h('h2', {}, title), inside);

const tones = { pending: 'going', open: 'going', payment: 'paused', sentBack: 'paused', approved: 'good', rejected: 'bad' };
const waits = (a) => ['draft', 'payment', 'sentBack'].includes(a.state) || a.unread > 0;
const applicationCard = (a) =>
  h(
    'li',
    { className: waits(a) && a.state !== 'draft' ? 'now' : '' },
    h('h2', {}, link(`#/application/${a.id}`, inLang(a.title, lang)), a.unread > 0 && h('span', { className: 'badge' }, `${w.messages}: ${a.unread}`)),
    h('p', {}, pill(w.states[a.state], tones[a.state]), a.number && ` ${a.number}`),
    h('p', { className: 'hint' }, [`${w.changedAt} ${day(a.changedAt)}`, a.dueAt && `${w.dueAt} ${day(a.dueAt)}`, ...a.at.map((p) => p.role)].filter(Boolean).join(' · ')), // prettier-ignore
  );
const serviceCard = (s) =>
  h(
    'li',
    {},
    h('h2', {}, link(`#/service/${s.key}`, inLang(s.name, lang))),
    h('p', {}, inLang(s.description, lang)),
    h(
      'p',
      { className: 'hint' },
      [
        s.registrations?.length > 1 && s.registrations.map((r) => inLang(r, lang)).join(', '),
        s.documents > 0 && w.documentsOf(s.documents),
        s.fees ? w.paid : w.free,
      ]
        .filter(Boolean)
        .join(' · '),
    ),
  );

// home is where people begin: a search, what of theirs is under way, and what
// they can apply for.
async function home() {
  const [{ services: all }, { applications: mine }] = await Promise.all([
    api('GET', '/services'),
    me.signedIn ? api('GET', '/applications?q=') : { applications: [] },
  ]);
  const find = h('input', { type: 'search', 'aria-label': w.findService, placeholder: w.findService });
  const under = mine.filter((a) => waits(a) || a.state === 'pending').sort((a, b) => waits(b) - waits(a));
  show(
    band(
      w.hello,
      h('p', {}, w.helloHint),
      h(
        'form',
        { className: 'find', role: 'search', onsubmit: () => (location.hash = `#/services/${encodeURIComponent(find.value.trim())}`) },
        find,
        h('button', { type: 'submit' }, w.find),
      ),
    ),
    under.length > 0 && [
      h('div', { className: 'row' }, h('h2', {}, w.mine), link('#/applications', w.allMine)),
      h('ul', { className: 'cards' }, under.slice(0, 3).map(applicationCard)),
    ],
    h('div', { className: 'row' }, h('h2', {}, w.services), all.length > 6 && link('#/services', w.allServices)),
    all.length ? h('ul', { className: 'cards' }, all.slice(0, 6).map(serviceCard)) : h('p', { className: 'hint' }, w.nothing),
  );
}

async function services(asked = '') {
  const { services: all } = await api('GET', '/services');
  const list = h('ul', { className: 'cards' });
  const find = h('input', { type: 'search', value: asked, 'aria-label': w.findService, placeholder: w.findService, oninput: () => draw() });
  const draw = () => {
    const q = find.value.trim().toLowerCase();
    const some = all.filter((s) => [s.name, s.description, ...(s.registrations || [])].some((t) => inLang(t, lang).toLowerCase().includes(q)));
    list.replaceChildren(...some.map(serviceCard));
    if (!some.length) list.replaceChildren(h('li', {}, w.nothing));
  };
  draw();
  show(band(w.services), find, list);
}

async function service(key) {
  const s = await api('GET', `/services/${encodeURIComponent(key)}`);
  show(
    band(inLang(s.name, lang), h('p', {}, inLang(s.description, lang))),
    h('h2', {}, w.about),
    h(
      'ul',
      { className: 'cards' },
      s.registrations.map((r) =>
        h(
          'li',
          {},
          h('strong', {}, inLang(r.name, lang)),
          h(
            'p',
            { className: 'hint' },
            [inLang(r.entity, lang), inLang(r.description, lang), r.basis && `${w.basis}: ${inLang(r.basis, lang)}`].filter(Boolean).join('. '),
          ),
        ),
      ),
    ),
    me.signedIn
      ? button(
          w.apply,
          async () => {
            const a = await api('POST', '/applications', { service: key });
            location.hash = `#/application/${a.application.id}`;
          },
          'main',
        )
      : me.signIn
        ? button(w.signInToApply, () => signIn(key), 'main')
        : h('p', { className: 'hint' }, w.noSignIn),
  );
}

async function applications() {
  const list = h('ul', { className: 'cards' });
  const find = h('input', { type: 'search', 'aria-label': w.find, placeholder: w.find, onchange: () => draw() });
  const draw = async () => {
    const { applications: all } = await api('GET', `/applications?q=${encodeURIComponent(find.value)}`);
    list.replaceChildren(...all.map(applicationCard));
    if (!all.length) list.replaceChildren(h('li', {}, w.nothing));
  };
  await draw();
  show(band(w.mine), find, list);
}

let leaving = null; // what is still to be saved of the form that is open

async function application(id) {
  const at = `/applications/${id}`;
  const again = () => application(id);
  // Somebody who comes back from paying is told at once.
  const fresh = await api('GET', at);
  const a = fresh.payments.some((p) => p.state === 'waiting' && p.reference) ? await api('POST', `${at}/payments/check`).catch(() => fresh) : fresh;
  const get = (f) => download(`${at}/documents/${f.id}`, f.name);
  const facts = [
    [w.state, pill(w.states[a.application.state], tones[a.application.state])],
    [w.number, a.application.number],
    [w.sentAt, day(a.application.sentAt)],
    [w.dueAt, a.application.endedAt ? '' : day(a.application.dueAt)],
  ];
  const head = band(
    inLang(a.application.title, lang),
    h(
      'dl',
      { className: 'facts' },
      facts.map(([k, v]) => v && h('div', {}, h('dt', {}, k), h('dd', {}, v))),
    ),
  );
  const said = a.history.filter((p) => p.note);
  const notes =
    said.length > 0 &&
    a.application.state !== 'approved' &&
    h('div', { className: 'marked' }, h('p', {}, h('strong', {}, said.at(-1).role)), h('p', {}, said.at(-1).note));
  if (a.open) {
    const form = wizard(a, {
      lang,
      pays: me.pays,
      say,
      download: get,
      call: (method, path, body) => api(method, at + path, body),
      scan: async (image) => (await api('POST', '/scan', { image })).text,
      signIn: () => signIn(),
      done: async () => {
        leaving = null;
        await again();
        say(w.sent);
      },
    });
    leaving = form.flush;
    const drop = button(w.deleteDraft, async () => {
      if (!drop.dataset.sure) {
        drop.dataset.sure = '1';
        drop.textContent = w.sure;
        return;
      }
      leaving = null;
      await api('DELETE', at);
      location.hash = '#/applications';
    }, 'quiet danger'); // prettier-ignore
    show(head, notes, form.el, messages(a, at, again), a.application.state === 'draft' && drop);
    return;
  }
  const results = a.documents.filter((d) => d.result);
  const files = a.documents.filter((d) => !d.result);
  const names = new Map(a.form.documents.map((d) => [d.id, inLang(d.name, lang)]));
  const row = (d) =>
    h(
      'li',
      {},
      h('strong', {}, names.get(d.document) || d.name),
      ' ',
      d.number && `№ ${d.number} `,
      h('small', {}, d.revokedAt ? w.revoked : d.validUntil ? w.validUntil(day(d.validUntil)) : ''),
      ' ',
      button(w.download, () => get(d)),
    );
  show(
    head,
    results.length > 0 && sheet(w.results, h('ul', { className: 'papers' }, results.map(row))),
    a.due.amount > 0 && sheet(
      w.fees,
      h('p', { className: 'sum' }, `${w.total}: ${money(a.due.amount, a.due.currency)}`),
      me.pays
        ? h(
            'div',
            { className: 'row' },
            button(w.pay, async () => location.assign((await api('POST', `${at}/payments`, {})).url), 'main'),
            button(w.checkPaid, async () => {
              await api('POST', `${at}/payments/check`);
              await again();
            }),
          )
        : a.form.cash && h('p', {}, w.payLater),
    ), // prettier-ignore
    sheet(w.where, h(
      'ol',
      { className: 'history' },
      a.history.map((p) =>
        h(
          'li',
          { className: p.state },
          h('strong', {}, p.role),
          ' ',
          inLang(p.entity, lang),
          ` · ${w.decisions[p.state]} · ${day(p.closedAt || p.from)}`,
          p.note && h('p', {}, p.note),
        ),
      ),
    )), // prettier-ignore
    messages(a, at, again),
    files.length > 0 && sheet(w.files, h('ul', { className: 'papers' }, files.map(row))),
    h('details', { className: 'sheet' }, h('summary', {}, w.answers), answered(a, lang)),
  );
}

function messages(a, at, again) {
  if (!a.messages.length && !a.mayWrite) return null;
  const text = h('textarea', { rows: 3, 'aria-label': w.write, required: true, maxLength: 5000 });
  if (a.messages.some((m) => !m.fromApplicant && !m.readAt)) api('POST', `${at}/messages/read`).catch(() => {});
  return h(
    'section',
    { className: 'sheet' },
    h('h2', {}, w.messages),
    h(
      'ol',
      { className: 'messages' },
      a.messages.map((m) =>
        h(
          'li',
          { className: m.fromApplicant ? 'mine' : '' },
          h('p', { className: 'hint' }, `${m.fromApplicant ? w.you : m.author || w.office} · ${when(m.createdAt)}`),
          h('p', {}, m.text),
        ),
      ),
    ),
    a.mayWrite &&
      h(
        'form',
        {
          onsubmit: async () => {
            await leaving?.();
            await api('POST', `${at}/messages`, { text: text.value });
            await again();
          },
        },
        text,
        h('button', { type: 'submit', className: 'quiet' }, w.sendMessage),
      ),
  );
}

async function documents() {
  const { documents: all } = await api('GET', '/documents');
  const row = (d) =>
    h(
      'li',
      {},
      h('strong', {}, inLang(d.title, lang)),
      ' ',
      d.number && `№ ${d.number} `,
      h('small', {}, d.revokedAt ? w.revoked : d.validUntil ? w.validUntil(day(d.validUntil)) : ''),
      ' ',
      link(`#/application/${d.application}`, d.applicationNumber || w.states.draft),
      ' ',
      button(w.download, () => download(`/applications/${d.application}/documents/${d.id}`, d.name)),
    );
  const results = all.filter((d) => d.result);
  const given = all.filter((d) => !d.result);
  show(
    band(w.papers),
    !all.length && h('p', {}, w.nothing),
    results.length > 0 && sheet(w.results, h('ul', { className: 'papers' }, results.map(row))),
    given.length > 0 && sheet(w.files, h('ul', { className: 'papers' }, given.map(row))),
  );
}

async function route() {
  const [, where = '', id = ''] = location.hash.split('/');
  try {
    await leaving?.();
  } catch (e) {
    say(e.message, true);
  }
  leaving = null;
  say('');
  top();
  if (!me.signedIn && ['applications', 'application', 'documents'].includes(where)) {
    show(band(w.mine), me.signIn ? button(w.signIn, () => signIn(), 'main') : h('p', {}, w.noSignIn));
    return;
  }
  try {
    if (where === 'service') await service(decodeURIComponent(id));
    else if (where === 'applications') await applications();
    else if (where === 'application') await application(id);
    else if (where === 'documents') await documents();
    else if (where === 'services') await services(decodeURIComponent(id));
    else await home();
  } catch (e) {
    show();
    say(e.message, true);
  }
}

addEventListener('hashchange', route);
say(w.loading);
me = await api('GET', '/me').catch(() => me);
await route();
const how = new URLSearchParams(location.search).get('signin');
if (how) {
  history.replaceState(null, '', '/portal');
  say(w.signin[how] || '', true);
}
