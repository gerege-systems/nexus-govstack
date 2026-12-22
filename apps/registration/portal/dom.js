// What the pages are made of. The portal, the desks and the designer use it.
let wrong = () => {};
export const whenWrong = (fn) => (wrong = fn);

// guard says what goes wrong. A form is never sent by the browser itself.
export const guard = (fn) => async (event) => {
  if (event?.type === 'submit') event.preventDefault();
  try {
    await fn(event);
  } catch (e) {
    wrong(e);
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

// fill puts things in place of what an element has.
export const fill = (el, ...inside) => el.replaceChildren(...inside.flat(9).filter((x) => x !== null && x !== undefined && x !== false));

export const button = (text, onclick, className = 'quiet') => h('button', { type: 'button', className, onclick }, text);

let ids = 0;
export const newID = () => `c${++ids}`;

export const when = (iso) => {
  if (!iso) return '';
  const d = new Date(iso);
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}.${p(d.getMonth() + 1)}.${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
};
export const day = (iso) => when(iso).slice(0, 10);

// inLang is a text of a service in a language, or in whichever it has.
export const inLang = (text, lang) =>
  typeof text === 'string' ? text : text?.[lang] || text?.[''] || text?.mn || text?.en || Object.values(text || {})[0] || '';

export const money = (amount, currency) => `${Number(amount).toLocaleString('en-US').replaceAll(',', ' ')} ${currency}`;

export const base64 = (file) =>
  new Promise((done, failed) => {
    const r = new FileReader();
    r.onload = () => done(r.result.slice(r.result.indexOf(',') + 1));
    r.onerror = () => failed(r.error);
    r.readAsDataURL(file);
  });
