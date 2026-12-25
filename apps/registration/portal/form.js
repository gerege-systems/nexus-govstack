// Forms as their service draws them, and the steps of applying. The block
// judges every change; the page shows what it says.
import { base64, button, fill, h, inLang, money, newID, smaller } from './dom.js';
import { words } from './words.js';

// The block takes no more rows in a table.
const mostRows = 500;

const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);

const asNumber = (text) => {
  const plain = text
    .trim()
    .replaceAll(/[\s\u00a0]/g, '')
    .replace(',', '.');
  if (plain === '') return null;
  return Number.isNaN(Number(plain)) ? text : Number(plain);
};

// masked puts in the signs of a mask that were left out: 99112233 is 9911-2233
// by 9999-9999.
function masked(text, mask) {
  if (!mask) return text;
  let out = '';
  let rest = [...text];
  for (const m of mask) {
    if (!rest.length) return out;
    if ('9A*'.includes(m) || rest[0] === m) out += rest.shift();
    else out += m;
  }
  return out + rest.join('');
}

// fields draws elements. on.change(id, value) is told of what is filled in, and
// on.act(id) of a button that is pressed. update() brings everything up to date
// with a judgement, and leaves the field where the person is typing alone.
export function fields(elements, { lang, on, locked = false, changed = {}, pictures = '/pictures/' }) {
  const w = words(lang);
  const parts = [];
  let faults = new Map();
  const touched = new Set();
  let showAll = false;

  const readable = (e, v) => {
    if (v === null || v === undefined || v === '') return w.empty;
    if (typeof v === 'boolean') return v ? w.yes : w.no;
    const called = (x) => inLang(e.options?.find((o) => o.value === x)?.label, lang) || String(x);
    return Array.isArray(v) ? v.map((x) => (typeof x === 'object' ? JSON.stringify(x) : called(x))).join(', ') : called(v);
  };

  // control is what a field is filled in with: its element, get and set.
  function control(e, id, name, described, tell) {
    const off = locked || e.fixed;
    const common = { id, name, disabled: off, 'aria-describedby': described, 'aria-required': e.required ? 'true' : null };
    const options = e.options || [];
    if (e.type === 'select') {
      const el = h(
        'select',
        { ...common, onchange: () => tell(el.value || null) },
        h('option', { value: '' }, w.choose),
        options.map((o) => h('option', { value: o.value }, inLang(o.label, lang))),
      );
      return { el, set: (v) => (el.value = v ?? '') };
    }
    if (e.type === 'radio' || e.type === 'checkboxes') {
      const one = e.type === 'radio';
      const boxes = options.map((o) =>
        h('input', {
          type: one ? 'radio' : 'checkbox',
          id: newID(),
          name: id,
          value: o.value,
          disabled: off,
          onchange: () => tell(one ? boxes.find((b) => b.checked)?.value || null : boxes.filter((b) => b.checked).map((b) => b.value)),
        }),
      );
      const el = h(
        'div',
        { className: 'choices' },
        boxes.map((b, i) => h('div', { className: 'check' }, b, h('label', { htmlFor: b.id }, inLang(options[i].label, lang)))),
      );
      return { el, group: true, set: (v) => boxes.forEach((b) => (b.checked = one ? b.value === v : (v || []).includes(b.value))) };
    }
    if (e.type === 'checkbox') {
      const el = h('input', { ...common, type: 'checkbox', onchange: () => tell(el.checked) });
      return { el, set: (v) => (el.checked = v === true) };
    }
    if (e.type === 'paragraph') {
      const el = h('textarea', { ...common, rows: 5, onchange: () => tell(el.value.trim() || null) });
      return { el, set: (v) => (el.value = v ?? '') };
    }
    const number = e.type === 'number';
    const el = h('input', {
      ...common,
      type: { date: 'date', email: 'email', phone: 'tel' }[e.type] || 'text',
      inputMode: number ? 'decimal' : '',
      autocomplete: { email: 'email', phone: 'tel' }[e.type] || 'off',
      placeholder: e.mask || '',
      onchange: () => {
        if (!number) el.value = masked(el.value.trim(), e.mask);
        tell(number ? asNumber(el.value) : el.value || null);
      },
    });
    return { el, set: (v) => (el.value = v ?? '') };
  }

  // field is one field with its name, hint and fault. where is its place in the
  // faults: "owners.0.name" in a table.
  function field(e, where, tell) {
    const id = newID();
    const wrong = h('p', { className: 'failed', id: `${id}w`, hidden: true });
    const was = h('p', { className: 'hint', hidden: true });
    const c = control(e, id, e.id, `${id}w ${id}h`, (v) => {
      touched.add(where());
      tell(v);
    });
    const text = [inLang(e.label, lang), e.required && !e.fixed && !locked && h('span', { className: 'must', title: w.required }, ' *')];
    const hint = e.hint && h('p', { className: 'hint', id: `${id}h` }, inLang(e.hint, lang));
    const scan =
      e.scan &&
      !locked &&
      on.scan &&
      (() => {
        const file = h('input', {
          type: 'file',
          accept: 'image/png,image/jpeg',
          hidden: true,
          onchange: async () => {
            if (!file.files.length) return;
            const text = await on.scan(await base64(await smaller(file.files[0])));
            file.value = '';
            const v = e.type === 'number' ? asNumber(text) : text;
            c.set(v);
            touched.add(where());
            tell(v);
          },
        });
        file.setAttribute('capture', 'environment');
        return [file, button(w.scan, () => file.click())];
      })();
    const el = c.group
      ? h('fieldset', { 'aria-describedby': `${id}w ${id}h` }, h('legend', {}, text), hint, c.el, wrong, was)
      : e.type === 'checkbox'
        ? h('div', { className: 'check' }, c.el, h('label', { htmlFor: id }, text), hint, wrong, was)
        : h('div', { className: 'field' }, h('label', { htmlFor: id }, text), hint, c.el, scan, wrong, was);
    if (e.half) el.classList.add('half');
    let shownValue;
    const set = (v) => {
      if (document.activeElement === c.el || same(shownValue, v)) return;
      shownValue = v;
      c.set(v);
    };
    return {
      el,
      focus: () => (c.group ? c.el.querySelector('input') : c.el)?.focus(),
      update(v) {
        set(v);
        shownValue = v;
        const message = faults.get(where());
        // What comes from the sign-in is nothing that they still have to come to.
        const show = !!message && (showAll || touched.has(where()) || (e.fixed && !!e.claim));
        wrong.hidden = !show;
        wrong.textContent = show ? message : '';
        (c.group ? el : c.el).setAttribute('aria-invalid', show ? 'true' : 'false');
        const c0 = changed[where()];
        was.hidden = !c0;
        if (c0) was.textContent = w.corrected(c0.by, readable(e, c0.from));
      },
    };
  }

  function table(e) {
    const body = h('div', { className: 'rows' });
    const wrong = h('p', { className: 'failed', hidden: true });
    const was = h('p', { className: 'hint', hidden: true });
    const off = locked || e.fixed;
    let rows = []; // of { cells, el }
    let value = [];
    const tell = (next) => {
      value = next;
      on.change(e.id, next);
    };
    const make = (n) => {
      const cells = e.elements.map((col) => [
        col,
        field(
          col,
          () => `${e.id}.${rows.indexOf(row)}.${col.id}`,
          (v) => {
            const at = rows.indexOf(row);
            tell(value.map((r, i) => (i === at ? { ...r, [col.id]: v } : r)));
          },
        ),
      ]);
      const row = {
        cells,
        el: h(
          'fieldset',
          { className: 'row-of' },
          h('legend', {}, w.row(n + 1)),
          h(
            'div',
            { className: 'grid' },
            cells.map(([, f]) => f.el),
          ),
          !off && button(w.removeRow, () => tell(value.filter((_, i) => i !== rows.indexOf(row))), 'quiet danger'),
        ),
      };
      return row;
    };
    const add = !off && button(w.addRow, () => tell([...value, {}]));
    const el = h(
      'section',
      { className: 'table' },
      h('h3', {}, inLang(e.label, lang), e.required && !off && h('span', { className: 'must' }, ' *')),
      e.hint && h('p', { className: 'hint' }, inLang(e.hint, lang)),
      body,
      add,
      wrong,
      was,
    );
    return {
      el,
      focus: () => (rows[0]?.cells[0][1].focus ?? (() => el.querySelector('button')?.focus()))(),
      update(v, columns) {
        value = Array.isArray(v) ? v : [];
        if (add) add.hidden = value.length >= mostRows;
        if (rows.length !== value.length) {
          rows = value.map(() => null);
          for (let i = 0; i < rows.length; i++) rows[i] = make(i);
          body.replaceChildren(...rows.map((r) => r.el));
        }
        rows.forEach((r, i) => {
          for (const [col, f] of r.cells) {
            f.update((columns?.[i] ?? value[i])?.[col.id] ?? value[i]?.[col.id]);
          }
        });
        const message = faults.get(e.id);
        wrong.hidden = !message || !(showAll || touched.has(e.id) || value.length > 0);
        wrong.textContent = message || '';
        was.hidden = !changed[e.id];
        if (changed[e.id]) was.textContent = w.corrected(changed[e.id].by, `${changed[e.id].from?.length || 0}`);
      },
    };
  }

  function draw(e) {
    let part;
    const label = () => inLang(e.label, lang);
    if (e.type === 'block') {
      const el = h(
        'section',
        { className: 'block' },
        label() && h('h3', {}, label()),
        e.hint && h('p', { className: 'hint' }, inLang(e.hint, lang)),
        h('div', { className: 'grid' }, (e.elements || []).map(draw)),
      );
      part = { el, update() {} };
    } else if (e.type === 'info') {
      const el = h('p', { className: 'info' });
      part = { el, text: true, update: (v) => (el.textContent = v ?? '') };
    } else if (e.type === 'image') part = { el: h('img', { src: pictures + e.image, alt: label() }), update() {} };
    else if (e.type === 'button')
      part = {
        el: h(
          'div',
          {},
          button(label(), () => on.act?.(e.id), 'main'),
        ),
        update() {},
      };
    else if (e.type === 'table') part = table(e);
    else
      part = field(
        e,
        () => e.id,
        (v) => on.change(e.id, v, e.acts),
      );
    if (locked && e.type === 'button') part.el.hidden = part.never = true;
    parts.push([e, part]);
    return part.el;
  }

  const el = h('div', { className: 'grid form' }, elements.map(draw));
  return {
    el,
    // answers are as they were filled in; the state has what they come to.
    update({ state, answers = {}, texts = {}, changed: now }) {
      changed = now || changed;
      faults = new Map(state.faults.map((f) => [f.field, f.message]));
      const shown = new Set(state.shown);
      for (const [e, p] of parts) {
        p.el.hidden = p.never || !shown.has(e.id);
        if (p.el.hidden) continue;
        if (p.text) p.update(texts[e.id]);
        else if (e.fixed || !(e.id in answers)) p.update(state.values[e.id]);
        else p.update(answers[e.id], state.values[e.id]);
      }
    },
    showFaults() {
      showAll = true;
    },
    // toFault goes to the first field that is wrong.
    toFault() {
      const first = parts.find(([e, p]) => !p.el.hidden && p.focus && [...faults.keys()].some((f) => f === e.id || f.startsWith(`${e.id}.`)));
      first?.[1].focus();
      return !!first;
    },
  };
}

const usualTypes = ['application/pdf', 'image/png', 'image/jpeg'];
const typeName = (t) => ({ 'application/pdf': 'PDF', 'image/png': 'PNG', 'image/jpeg': 'JPEG' })[t] || t;

// uploads are the documents that are asked for. save(document, file) and
// remove(id) come back when it is done.
export function uploads(needs, kinds, files, { lang, save, remove, download, marks = [] }) {
  const w = words(lang);
  if (!needs.length) return h('p', {}, w.noDocuments);
  return h(
    'ul',
    { className: 'papers' },
    needs.map((n) => {
      const kind = kinds.find((k) => k.id === n.document);
      const have = files.find((f) => f.document === n.document && !f.result);
      const types = kind.accept?.length ? kind.accept : usualTypes;
      const upload = n.how.includes('upload');
      const mark = marks.find((m) => m.document === n.document);
      const file = h('input', { type: 'file', hidden: true, accept: types.join(','), onchange: () => file.files.length && save(n.document, file.files[0]) });
      return h(
        'li',
        { className: mark ? 'marked' : '' },
        h('strong', {}, inLang(kind.name, lang)),
        ' ',
        h('small', {}, n.optional ? w.optional : w.required, ', ', n.how.map((x) => ({ upload: w.uploadHow, bring: w.bring, sign: w.sign })[x]).join(', ')),
        kind.description && h('p', { className: 'hint' }, inLang(kind.description, lang)),
        mark && h('p', { className: 'failed' }, mark.note),
        have &&
          h(
            'p',
            {},
            `${w.given}: `,
            button(have.name, () => download(have), 'link'),
          ),
        upload && [
          file,
          h(
            'div',
            { className: 'row' },
            button(have ? w.replace : w.upload, () => file.click(), have ? 'quiet' : 'main'),
            have && button(w.remove, () => remove(have.id)),
          ),
          h('p', { className: 'hint' }, w.fileHint(types.map(typeName).join(', '), kind.maxMB || 10)),
        ],
      );
    }),
  );
}

// wizard goes through the screens of an application. call(method, path, body)
// asks the block; path is from the application's own address. signIn, where there
// is one, begins the sign-in again.
export function wizard(app, { lang, call, scan, download, pays, done, say, signIn }) {
  const w = words(lang);
  let judged = app;
  let at = 0;
  let current = null; // the fields that are on the page
  let confirmed = false;
  const root = h('div', { className: 'wizard' });
  const kinds = app.form.documents || [];
  const registration = (id) => app.form.registrations.find((r) => r.id === id);
  const screens = () => app.form.screens.filter((s) => judged.state.screens.includes(s.id));

  // Changes go out one after the other, and those made meanwhile go together.
  let waiting = {};
  let sending = null;
  function change(id, value, acts) {
    waiting[id] = value;
    judged.answers = { ...judged.answers, [id]: value };
    return acts && value !== null ? act(id, false) : flush();
  }
  async function flush() {
    if (sending) return sending;
    if (!Object.keys(waiting).length) return undefined;
    sending = send();
    try {
      return await sending;
    } finally {
      sending = null;
    }
  }
  async function send() {
    while (Object.keys(waiting).length) {
      const values = waiting;
      waiting = {};
      say(w.saving);
      try {
        take(await call('PATCH', '', { values }));
      } catch (e) {
        waiting = { ...values, ...waiting };
        throw e;
      }
      say(w.saved);
    }
  }
  function take(next) {
    judged = { ...next, answers: { ...next.answers, ...waiting } };
    for (const key of ['marks', 'documents', 'payments']) if (next[key]) app[key] = next[key];
    refresh();
  }
  // refresh is after a judgement: the fields stay, what depends on them changes.
  function refresh() {
    const here = root.dataset.screen;
    const all = screens();
    if (!all.some((s) => s.id === here)) at = Math.min(at, all.length - 1);
    if (all[at]?.id !== here)
      at = Math.max(
        0,
        all.findIndex((s) => s.id === here),
      );
    crumbs();
    current?.update(judged);
    side?.();
    const lacks = signIn && judged.state.faults.find((f) => f.code === 'CLAIM' && f.screen === root.dataset.screen);
    unshared.hidden = !lacks;
    fill(
      unshared,
      lacks && [
        h('p', {}, lacks.message),
        button(w.signInAgain, async () => {
          await flush();
          signIn();
        }),
      ],
    );
  }
  const unshared = h('div', { className: 'marked', role: 'note', hidden: true });

  const nav = h('nav', { 'aria-label': w.where });
  let side = null;
  function crumbs() {
    const wrong = new Set(judged.state.faults.map((f) => f.screen));
    fill(
      nav,
      h(
        'ol',
        { className: 'steps' },
        screens().map((s, i) =>
          h(
            'li',
            {},
            h(
              'button',
              { type: 'button', 'aria-current': i === at ? 'step' : null, className: i < at && wrong.has(s.id) ? 'wrong' : '', onclick: () => go(i) },
              inLang(s.name, lang),
            ),
          ),
        ),
      ),
    );
  }

  async function go(to) {
    await flush();
    at = to;
    show();
    root.scrollIntoView({ block: 'start' });
    root.querySelector('h2')?.focus();
  }

  async function next() {
    // A field that is being typed in tells of its change when it is left.
    document.activeElement?.blur();
    await flush();
    const here = screens()[at];
    if (here.kind !== 'payment' && judged.state.faults.some((f) => f.screen === here.id)) {
      current?.showFaults();
      current?.update(judged);
      side?.(true);
      if (!current?.toFault()) root.querySelector('.missing')?.focus();
      say(w.problems.INCOMPLETE, true);
      return;
    }
    say('');
    await go(at + 1);
  }

  // act does what a button is for, or what follows when a field has changed.
  async function act(id, pressed = true) {
    if (pressed) document.activeElement?.blur();
    await flush();
    const out = await call('POST', `/actions/${id}`, { values: {} });
    take(out);
    const did = out.did;
    if (did.files?.length || did.wrong?.length) app.documents = (await call('GET', '')).documents;
    if (did.wrong?.length) {
      current?.showFaults();
      current?.update(judged);
      current?.toFault();
    }
    if (did.bad) say(did.bad, true);
    else if (did.say?.length) say(did.say.join(' '));
    if (did.go?.startsWith('https://')) location.assign(did.go);
    else if (did.go)
      await go(
        Math.max(
          0,
          screens().findIndex((s) => s.id === did.go),
        ),
      );
  }

  const fees = () => {
    const all = judged.state.fees;
    return all.length
      ? h(
          'ul',
          {},
          all.map((f) =>
            h(
              'li',
              {},
              inLang(app.form.fees[f.id]?.name, lang),
              ': ',
              f.amount === null ? w.amountLater : money(f.amount, f.currency),
              f.paid && ` (${w.paidAlready.toLowerCase().replace('.', '')})`,
            ),
          ),
        )
      : h('p', {}, w.free);
  };
  const kindName = (id) => inLang(kinds.find((k) => k.id === id)?.name, lang);

  const views = {
    guide() {
      const box = h('div', { 'aria-live': 'polite' });
      side = () => {
        const st = judged.state;
        const choose = async (id, on) => {
          await flush();
          const chosen = st.registrations.filter((r) => !r.mandatory && (r.id === id ? on : r.chosen)).map((r) => r.id);
          take(await call('PATCH', '', { chosen }));
          say(w.saved);
        };
        fill(
          box,
          h('h3', {}, w.about),
          h(
            'ul',
            { className: 'cards' },
            st.registrations.map((r) => {
              const x = registration(r.id);
              const box = h('input', {
                type: 'checkbox',
                id: `r-${r.id}`,
                checked: r.chosen,
                disabled: r.mandatory,
                onchange: () => choose(r.id, box.checked),
              });
              return h(
                'li',
                { className: 'check' },
                box,
                h('label', { htmlFor: `r-${r.id}` }, inLang(x.name, lang)),
                h(
                  'p',
                  { className: 'hint' },
                  [
                    r.mandatory ? w.mandatory : w.optional,
                    inLang(x.entity, lang),
                    inLang(x.description, lang),
                    x.basis && `${w.basis}: ${inLang(x.basis, lang)}`,
                  ]
                    .filter(Boolean)
                    .join('. '),
                ),
              );
            }),
          ),
          st.results.length > 0 && [
            h('h3', {}, w.youGet),
            h(
              'ul',
              {},
              st.results.map((r) => h('li', {}, kindName(r.document))),
            ),
          ],
          st.documents.length > 0 && [
            h('h3', {}, w.youNeed),
            h(
              'ul',
              {},
              st.documents.map((d) => h('li', {}, kindName(d.document), d.optional && ` (${w.optional})`)),
            ),
          ],
          h('h3', {}, w.fees),
          fees(),
        );
      };
      return box;
    },
    documents() {
      const box = h('div', {});
      side = () => {
        fill(
          box,
          uploads(judged.state.documents, kinds, app.documents, {
            lang,
            marks: app.marks,
            download,
            async save(document, file) {
              await flush();
              say(w.saving);
              await call('POST', '/documents', { document, name: file.name, type: file.type, content: await base64(file) });
              take(await call('GET', ''));
              say(w.saved);
            },
            async remove(id) {
              await call('DELETE', `/documents/${id}`);
              take(await call('GET', ''));
            },
          }),
        );
      };
      return box;
    },
    payment() {
      const box = h('div', {});
      side = () => {
        const due = judged.due;
        fill(
          box,
          fees(),
          due.amount > 0
            ? [
                h('p', { className: 'sum' }, `${w.total}: ${money(due.amount, due.currency)}`),
                pays
                  ? h(
                      'div',
                      { className: 'row' },
                      button(
                        w.pay,
                        async () => {
                          const p = await call('POST', '/payments', { returnUrl: location.href });
                          if (p.url) location.assign(p.url);
                          else take(await call('GET', ''));
                        },
                        'main',
                      ),
                      button(w.checkPaid, async () => {
                        take(await call('POST', '/payments/check'));
                        say(judged.due.amount > 0 ? w.notPaid : w.paidAlready, judged.due.amount > 0);
                      }),
                    )
                  : null,
                app.form.cash && h('p', {}, pays ? w.orAtDesk : w.payAtDesk),
              ]
            : h('p', {}, w.nothingToPay),
        );
      };
      return box;
    },
    send() {
      const box = h('div', {});
      side = () => {
        const st = judged.state;
        const names = new Map(app.form.screens.map((s) => [s.id, inLang(s.name, lang)]));
        const agree = h('input', { type: 'checkbox', id: 'confirmed', checked: confirmed, onchange: () => (confirmed = agree.checked) });
        fill(
          box,
          h('h3', {}, w.review),
          st.faults.length
            ? [
                h('p', { className: 'failed' }, w.missing),
                h(
                  'ul',
                  { className: 'missing', tabIndex: -1 },
                  st.faults.map((f) => {
                    const i = screens().findIndex((s) => s.id === f.screen);
                    return h('li', {}, i >= 0 ? button(`${names.get(f.screen)}: ${f.message}`, () => go(i), 'link') : f.message);
                  }),
                ),
              ]
            : [
                h('p', {}, w.ready),
                h('div', { className: 'check' }, agree, h('label', { htmlFor: 'confirmed' }, w.confirm)),
                button(
                  w.send,
                  async () => {
                    if (!agree.checked) {
                      agree.focus();
                      say(w.confirm, true);
                      return;
                    }
                    await flush();
                    await call('POST', '/send', { confirmed: true });
                    await done();
                  },
                  'main',
                ),
              ],
        );
      };
      return box;
    },
  };

  function show() {
    const all = screens();
    const s = all[at];
    speechSynthesis?.cancel();
    if (!s) return;
    root.dataset.screen = s.id;
    side = null;
    current = s.elements.length ? fields(s.elements, { lang, on: { change, act, scan }, changed: app.changed }) : null;
    const more = views[s.kind]?.();
    const marks = (app.marks || []).filter((m) => m.field);
    const form = h(
      'form',
      {
        noValidate: true,
        onsubmit: async () => {
          if (at < screens().length - 1) await next();
        },
      },
      h('h2', { tabIndex: -1 }, inLang(s.name, lang)),
      marks.length > 0 &&
        h(
          'div',
          { className: 'marked', role: 'note' },
          h('p', {}, w.fix),
          h(
            'ul',
            {},
            marks.map((m) => h('li', {}, `${nameOf(m.field)}: ${m.note}`)),
          ),
        ),
      unshared,
      current?.el,
      more,
      h(
        'div',
        { className: 'row bottom' },
        at > 0 && button(w.back, () => go(at - 1)),
        at < all.length - 1 && h('button', { type: 'submit' }, w.next),
        'speechSynthesis' in window && readAloud(() => form),
      ),
    );
    fill(root, nav, form);
    refresh();
  }
  const nameOf = (id) => {
    let found = id;
    const look = (all) => all?.forEach((e) => (e.id === id ? (found = inLang(e.label, lang)) : look(e.elements)));
    app.form.screens.forEach((s) => look(s.elements));
    return found;
  };

  function readAloud(what) {
    const b = button(w.readAloud, () => {
      if (speechSynthesis.speaking) {
        speechSynthesis.cancel();
        return;
      }
      // innerText is what can be seen, without what is hidden.
      const u = new SpeechSynthesisUtterance([...what().children].slice(0, -1).map((c) => c.innerText).join('. ')); // prettier-ignore
      u.lang = lang === 'mn' ? 'mn-MN' : 'en-US';
      u.onend = () => (b.textContent = w.readAloud);
      b.textContent = w.stopReading;
      speechSynthesis.speak(u);
    });
    return b;
  }

  show();
  return { el: root, flush };
}

// answered shows what was filled in, and lets nobody change it.
export function answered(app, lang) {
  return app.form.screens
    .filter((s) => s.elements.length && app.state.screens.includes(s.id))
    .map((s) => {
      const f = fields(s.elements, { lang, on: { change() {} }, locked: true, changed: app.changed });
      f.update({ ...app, state: { ...app.state, faults: [] }, answers: {} });
      return h('section', {}, h('h3', {}, inLang(s.name, lang)), f.el);
    });
}
