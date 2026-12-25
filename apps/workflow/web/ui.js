// What every view is made of: elements, calls to the block, and forms.
export const $ = (id) => document.getElementById(id);

let token = '';
export const useToken = (t) => (token = t);

// What has to be done before another view is shown, such as saving a draft.
let leaving = null;
export const beforeLeaving = (fn) => (leaving = fn);
export async function leave() {
  await leaving?.();
  leaving = null;
}

export const say = (text, failed = false) => {
  $('status').textContent = text;
  $('status').classList.toggle('failed', failed);
};

export const when = (iso) => {
  if (!iso) return '';
  const d = new Date(iso);
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}.${p(d.getMonth() + 1)}.${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
};

// What the block says by code, for people who read Mongolian. Anything else is
// shown as the block says it.
const words = {
  KEY_TAKEN: 'Ийм кодтой процесс байна.',
  USED: 'Ажиллаж байсан процессыг устгахгүй. Оронд нь унтраана уу.',
  FAULTS: 'Процессыг энэ хэвээр нь ажиллуулах боломжгүй. Доорх алдааг засна уу.',
  NO_START: 'Энэ процесс зөвхөн мессежээр эсвэл цагаар эхэлдэг.',
  NOT_STUCK: 'Гацсан алхам алга.',
  NOT_CLAIMED: 'Энэ даалгаврыг процесс нэг хүнд өгсөн.',
  SUSPENDED: 'Процесс түр зогссон байна.',
  OVER: 'Энэ аль хэдийн дууссан байна.',
  TOO_LARGE: 'Файл хэт том байна.',
};

export class Problem extends Error {
  constructor(message, code, details) {
    super(message);
    this.code = code;
    this.details = details;
  }
}

async function send(path, init, again) {
  const res = await fetch(path, { ...init, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', ...init.headers } });
  // The launch token is short-lived: ask the shell for a fresh one, once.
  if (res.status === 401 && again) {
    token = await window.NexusApp.refreshToken();
    return send(path, init, false);
  }
  if (res.ok) return res;
  if (res.status === 401) throw new Problem('Дахин нэвтэрнэ үү.');
  if (res.status === 403) throw new Problem('Зөвхөн энэ блокийг ажиллуулдаг байгууллагын админ нээнэ.');
  const said = await res.json().catch(() => ({}));
  throw new Problem(words[said.code] || said.error || 'Алдаа гарлаа, дахин оролдоно уу.', said.code, said.details);
}

export async function api(path, method = 'GET', body = undefined, headers = {}) {
  const res = await send(path, { method, headers, body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body) }, true);
  return res.status === 204 ? null : res.json();
}

// save hands a file of the block to the person.
export async function save(path, name) {
  const url = URL.createObjectURL(await (await send(path, {}, true)).blob());
  h('a', { href: url, download: name }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

export const guard = (fn) => async (event) => {
  event?.preventDefault();
  try {
    await fn(event);
  } catch (e) {
    say(e.message, true);
  }
};

// h makes an element. A handler is guarded: what goes wrong is said.
export function h(tag, props = {}, ...inside) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), guard(v));
    else if (k in el && k !== 'list') el[k] = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...inside.flat(9).filter((x) => x !== null && x !== undefined && x !== false));
  return el;
}

export const button = (text, onclick, className = 'quiet') => h('button', { type: 'button', className, onclick }, text);

// sure is a button that does what cannot be undone: the second press does it.
export function sure(text, fn) {
  const b = button(
    text,
    async () => {
      if (!b.dataset.sure) {
        b.dataset.sure = '1';
        b.textContent = 'Итгэлтэй байна уу?';
        setTimeout(() => {
          delete b.dataset.sure;
          b.textContent = text;
        }, 5000);
        return;
      }
      await fn();
    },
    'quiet danger',
  );
  return b;
}

export function table(heads, rows, caption) {
  if (!rows.length) return h('p', { className: 'hint' }, 'Одоогоор хоосон байна.');
  return h(
    'div',
    { className: 'scroll', tabIndex: 0, role: 'region', 'aria-label': caption },
    h(
      'table',
      {},
      h('caption', {}, caption),
      h(
        'thead',
        {},
        h(
          'tr',
          {},
          heads.map((x) => h('th', { scope: 'col' }, x)),
        ),
      ),
      h('tbody', {}, rows),
    ),
  );
}

// pill is a state: one word, in the tone it has on every page.
export const pill = (text, tone = '') => h('span', { className: `pill ${tone}` }, text);

export const cells = (...all) =>
  h(
    'tr',
    {},
    all.map((c) => h('td', {}, c)),
  );

let labels = 0;
export function labelled(text, control, hint) {
  control.id ||= `c${++labels}`;
  if (control.type === 'checkbox')
    return h('div', { className: 'check' }, control, h('label', { htmlFor: control.id }, text), hint && h('p', { className: 'hint' }, hint));
  return h('div', { className: 'field' }, h('label', { htmlFor: control.id }, text), control, hint && h('p', { className: 'hint' }, hint));
}

export const input = (value = '', more = {}) => h('input', { type: 'text', value: value ?? '', ...more });
export const check = (checked, more = {}) => h('input', { type: 'checkbox', checked: !!checked, ...more });
export const area = (value = '', more = {}) => h('textarea', { value, rows: 4, spellcheck: false, ...more });
export const select = (options, value, more = {}) =>
  h(
    'select',
    more,
    options.map(([v, text]) => h('option', { value: v, selected: v === value }, text)),
  );

// many is a list of boxes, of which value() says which are ticked.
export function many(legend, options, chosen) {
  const boxes = options.map(([v, text]) => [v, check(chosen.includes(v)), text]);
  const el = h(
    'fieldset',
    {},
    h('legend', {}, legend),
    boxes.map(([, box, text]) => labelled(text, box)),
  );
  return { el, value: () => boxes.filter(([, box]) => box.checked).map(([v]) => v) };
}

// dialog asks for something. done gets the form's answer; what is wrong with it
// is said inside, and the dialog stays.
export function dialog(title, inside, done, doneText = 'Хадгалах') {
  const wrong = h('div', { className: 'failed', role: 'alert' });
  const close = () => {
    d.close();
    d.remove();
  };
  const form = h(
    'form',
    { method: 'dialog' },
    h('h2', {}, title),
    inside,
    wrong,
    h('div', { className: 'row' }, done && h('button', { type: 'submit' }, doneText), button('Хаах', close)),
  );
  const d = h('dialog', { 'aria-label': title }, form);
  d.addEventListener('cancel', () => d.remove());
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    wrong.replaceChildren();
    try {
      if ((await done()) !== false) close();
    } catch (e) {
      wrong.replaceChildren(
        h('p', {}, e.message),
        Array.isArray(e.details)
          ? h(
              'ul',
              {},
              e.details.slice(0, 20).map((x) => h('li', {}, x.message)),
            )
          : '',
      );
    }
  });
  document.body.append(d);
  d.showModal();
  return { close, el: d };
}

export const parsed = (text, what) => {
  if (!text.trim()) return undefined;
  try {
    return JSON.parse(text);
  } catch {
    throw new Error(`${what}: JSON биш байна.`);
  }
};

// named is a JSON object, which is what values are written as; nothing is none.
export const named = (text, what) => {
  const v = parsed(text, what) ?? {};
  if (typeof v !== 'object' || Array.isArray(v)) throw new Error(`${what}: нэр, утгыг хосоор нь бичнэ үү. Жишээ нь: {"amount": 1000}`);
  return v;
};
