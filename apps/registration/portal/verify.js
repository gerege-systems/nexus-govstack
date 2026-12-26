// Whether a certificate is real, for whoever holds one.
import { button, day, h, inLang, whenWrong } from './dom.js';
import { keepLanguage, readLanguage, words } from './words.js';

const lang = readLanguage();
const w = words(lang);
document.documentElement.lang = lang;
document.title = w.verifyTitle;
const status = document.getElementById('status');
whenWrong(() => (status.textContent = w.failed));

const code = h('input', { type: 'text', id: 'code', required: true, autocomplete: 'off', placeholder: 'XXXX-XXXX-XXXX-XXXX', maxLength: 40 });
const result = h('section', { className: 'result', 'aria-live': 'polite' });

async function check() {
  const plain = code.value.toUpperCase().replaceAll(/[^A-Z0-9]/g, '');
  if (!plain) return;
  code.value = plain.match(/.{1,4}/g).join('-');
  const res = await fetch(`/v1/verify/${encodeURIComponent(code.value)}`);
  if (res.status === 404) {
    result.replaceChildren(h('p', { className: 'verdict bad' }, w.noCertificate));
    return;
  }
  if (!res.ok) throw new Error();
  const c = await res.json();
  const facts = [
    [w.service, inLang(c.service, lang)],
    [w.number, c.number],
    [w.givenAt, day(c.givenAt)],
    [w.until, c.validUntil ? day(c.validUntil) : w.forever],
    [w.fileHash, c.sha256],
  ];
  result.replaceChildren(
    h('p', { className: `verdict ${c.state === 'valid' ? 'good' : 'bad'}` }, w.verified[c.state]),
    h('h2', {}, inLang(c.name, lang)),
    h(
      'dl',
      { className: 'facts' },
      facts.map(([k, v]) => h('div', {}, h('dt', {}, k), h('dd', {}, v))),
    ),
  );
}

document.getElementById('top').replaceChildren(
  h('a', { href: '/portal' }, w.title),
  h(
    'nav',
    { 'aria-label': w.menu },
    h('a', { href: '/portal' }, w.home),
    h('a', { href: '/portal#/services' }, w.services),
    h('a', { href: '/verify', 'aria-current': 'page' }, w.check),
  ),
  h(
    'div',
    { className: 'row' },
    button(w.language, () => {
      keepLanguage(lang === 'mn' ? 'en' : 'mn');
      location.reload();
    }),
  ),
);
document.getElementById('view').replaceChildren(
  h('div', { className: 'band' }, h('div', {}, h('h1', {}, w.verifyTitle), h('p', {}, w.verifyHint))),
  h(
    'form',
    {
      className: 'sheet',
      onsubmit: async () => {
        await check();
      },
    },
    h('label', { htmlFor: 'code' }, w.code),
    code,
    h('button', { type: 'submit' }, w.verify),
  ),
  result,
);
const given = location.pathname.split('/')[2];
if (given) {
  code.value = decodeURIComponent(given);
  await check();
}
