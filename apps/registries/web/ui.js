// What every view is made of: elements, calls to the block, and forms.
export const $ = (id) => document.getElementById(id);

let token = '';
export const useToken = (t) => (token = t);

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
  BREAKING: 'Өмнөх хувилбарыг ашигладаг системд нөлөөлөх өөрчлөлт байна.',
  NO_KEY: 'Нууц талбартай тул эхлээд Тохиргоо хэсэгт шифрлэх түлхүүр үүсгэнэ үү.',
  NO_CHANGE: 'Ноорог нь нийтэлсэн хувилбартай ижил байна.',
  CODE_TAKEN: 'Ийм кодтой бүртгэл байна.',
  VERSION_TAKEN: 'Ийм хувилбар өмнө нь гарсан байна.',
  NOT_EMPTY: 'Бичлэгтэй бүртгэлийг устгахгүй. Архивлана уу.',
  LAST_VERSION: 'Цорын ганц хувилбарыг устгавал бичлэгийг хэн ч уншиж чадахгүй болно.',
  LINKED: 'Энэ бичлэгтэй холбогдсон өөр бичлэг байна.',
  ARCHIVED: 'Бүртгэл архивласан тул зөвхөн уншина.',
  NOT_PUBLISHED: 'Бүртгэлийг эхлээд нийтэлнэ үү.',
  NO_SHARING: 'Тохиргоо хэсэгт холбоосоор хуваалцахыг зөвшөөрөөгүй байна.',
  NO_ADDRESS: 'Блокийн өөрийнх нь хаягийг (REGISTRIES_URL) тохируулаагүй байна.',
  NOT_OPEN: 'Зөвхөн нээлттэй ангиллын бүртгэлийг хүн бүр уншина.',
  ROWS: 'Алдаатай мөр байгаа тул юу ч оруулсангүй.',
  TOO_LARGE: 'Файл хэт том байна.',
  NO_SCRIPTS: 'Триггерт JavaScript байна. Энэ блок скрипт ажиллуулахаар тохируулагдаагүй (REGISTRIES_SCRIPTS).',
  NO_CONSENT_BLOCK: 'Энэ блокт Consent блокийн хаягийг (CONSENT_URL) тохируулаагүй байна.',
  NO_CONSENT: 'Энэ хүний хүчинтэй зөвшөөрөл алга.',
  CONSENT_UNAVAILABLE: 'Consent блок хариу өгөхгүй байна.',
  IN_USE: 'Энэ загвараар өгсөн эрх байгаа тул устгахгүй.',
  TOO_SLOW: 'Хайлт хэт удаж байна. Нөхцөлөө нарийсгана уу.',
};

// What is wrong with a value, in the block's words and in these.
const values = [
  [/^is required$/, 'заавал бөглөнө'],
  [/^is at least (.+)$/, '$1-ээс багагүй байна'],
  [/^is at most (.+)$/, '$1-ээс ихгүй байна'],
  [/^has at least (\d+) characters$/, '$1 тэмдэгтээс багагүй байна'],
  [/^has at most (\d+) characters$/, '$1 тэмдэгтээс ихгүй байна'],
  [/^is not one of the choices$/, 'сонголтод байхгүй утга байна'],
  [/^does not have the form (.+)$/, '$1 хэлбэрт таарахгүй байна'],
  [/^is a number$/, 'тоо байна'],
  [/^is a whole number$/, 'бүхэл тоо байна'],
  [/^is a date like (.+)$/, 'огноо $1 хэлбэртэй байна'],
  [/^is an email address$/, 'и-мэйл хаяг байна'],
  [/^another record has the same (.+)$/, '$1 нь өөр бичлэгтэй давхцаж байна'],
  [/^(\S+) has no (.+) (\S+)$/, '$1 бүртгэлд ийм $2 алга: $3'],
  [/^there is no such field, or it is not yours to use$/, 'ийм талбар алга'],
];
const inWords = (text) => {
  for (const [form, mn] of values) if (form.test(text)) return text.replace(form, mn);
  return text;
};
const line = (x) => [x.row && `${x.row}-р мөр`, x.field, x.message ? inWords(x.message) : x.change].filter(Boolean).join(': ');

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
  throw new Problem(
    words[said.code] ||
      (said.code === 'INVALID' && said.details?.length ? said.details.map(line).join('. ') : said.error && inWords(said.error)) ||
      'Алдаа гарлаа, дахин оролдоно уу.',
    said.code,
    said.details,
  );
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

// picture shows an image of the block. It goes when the dialog does.
export async function picture(path, name) {
  const url = URL.createObjectURL(await (await send(path, {}, true)).blob());
  const box = dialog(name, h('img', { src: url, alt: name, className: 'picture' }));
  box.el.addEventListener('close', () => URL.revokeObjectURL(url));
}

export const base64 = (file) =>
  new Promise((ok, fail) => {
    const r = new FileReader();
    r.onload = () => ok(String(r.result).split(',')[1] || '');
    r.onerror = () => fail(new Error('Файлыг уншиж чадсангүй.'));
    r.readAsDataURL(file);
  });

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
        Array.isArray(e.details) && e.code !== 'INVALID'
          ? h(
              'ul',
              {},
              e.details.slice(0, 20).map((x) => h('li', {}, line(x))),
            )
          : '',
      );
    }
  });
  document.body.append(d);
  d.showModal();
  return { close, el: d };
}

// inOrder are the fields of a schema as they were added: JSON from the block has
// them by name.
export const inOrder = (properties) => Object.entries(properties || {}).sort(([, a], [, b]) => (a.id || Infinity) - (b.id || Infinity) || 0);

export const parsed = (text, what) => {
  if (!text.trim()) return undefined;
  try {
    return JSON.parse(text);
  } catch {
    throw new Error(`${what}: JSON биш байна.`);
  }
};
