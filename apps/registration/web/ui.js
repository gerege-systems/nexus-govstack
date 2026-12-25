// What every view is made of: elements, calls to the block, and forms.
import { button, h, newID, whenWrong } from '/portal/files/dom.js';

export { base64, button, day, fill, guard, h, inLang, money, newID, pill, when } from '/portal/files/dom.js';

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

whenWrong((e) => say(e.message, true));

// What the block says by code, for people who read Mongolian. Anything else is
// shown as the block says it.
const words = {
  EXISTS: 'Ийм кодтой үйлчилгээ байна.',
  USED: 'Ашиглагдаж байгаа тул устгахгүй.',
  FAULTS: 'Энэ хэвээр нь нийтлэх боломжгүй. Алдааг засна уу.',
  CHANGED: 'Өөр хүн энэ үйлчилгээг өөрчилсөн байна. Дахин нээж үргэлжлүүлнэ үү.',
  TAKEN: 'Энэ өргөдлийг өөр ажилтан авсан байна.',
  NOT_CLAIMED: 'Эхлээд өргөдлийг өөр дээрээ авна уу.',
  NOT_AN_OPERATOR: 'Админ өргөдөл авахгүй. Хүмүүс хэсэгт нэмсэн ажилтан авна.',
  OVER: 'Өргөдлийг аль хэдийн шийдвэрлэсэн байна.',
  SENT: 'Өргөдлийг аль хэдийн илгээсэн байна.',
  INCOMPLETE: 'Дутуу зүйл байна.',
  QR_CODE: 'QR кодод багтахгүй урт бичвэр байна. Хариултыг нь богиносгуулахаар буцаана уу.',
  REVOKED: 'Энэ гэрчилгээг хүчингүй болгосон тул дахин бэлтгэхгүй.',
  NOTHING_DUE: 'Төлөх хураамж алга.',
  NO_MESSAGES: 'Энэ үйлчилгээнд ажилтан мессеж бичихгүй.',
  BUSY: 'Одоо ачаалалтай байна. Түр хүлээгээд дахин оролдоно уу.',
  NO_CODE: 'Зургаас код олдсонгүй.',
  TOO_MANY_ROWS: 'Хүснэгт хамгийн ихдээ 500 мөртэй байна.',
  FILE_TYPE: 'Энэ төрлийн файл авахгүй.',
  FILE_SIZE: 'Файл хэт том байна.',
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
  if (res.status === 403) throw new Problem('Танд энэ эрх алга.', 'FORBIDDEN');
  const said = await res.json().catch(() => ({}));
  throw new Problem(words[said.code] || said.error || 'Алдаа гарлаа, дахин оролдоно уу.', said.code, said.details);
}

// api calls the block. raw gives the answer as it is, for files.
export async function api(path, method = 'GET', body = undefined, headers = {}, raw = false) {
  const res = await send(path, { method, headers, body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body) }, true);
  if (raw) return res;
  return res.status === 204 ? null : res.json();
}

// save hands a file of the block to the person.
export async function save(path, name) {
  const url = URL.createObjectURL(await (await send(path, {}, true)).blob());
  h('a', { href: url, download: name }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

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

export function labelled(text, control, hint) {
  control.id ||= newID();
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

// pairs are written one on a line: name = formula.
export const pairsText = (all) => (all || []).map((p) => `${p.name} = ${p.value}`).join('\n');
export const readPairs = (text) =>
  text
    .split('\n')
    .filter((l) => l.trim())
    .map((l) => {
      const i = l.indexOf('=');
      return i < 0 ? { name: l.trim(), value: '' } : { name: l.slice(0, i).trim(), value: l.slice(i + 1).trim() };
    });
