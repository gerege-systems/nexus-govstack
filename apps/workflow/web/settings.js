// What processes need around them: other systems, times to start at, people and
// their groups.
import { api, area, button, cells, check, dialog, h, input, labelled, many, pill, say, select, sure, table, when } from './ui.js';

export async function connections(show) {
  const { connections: all } = await api('/v1/connections');
  const again = () => connections(show);
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Холболт'), button('Холболт нэмэх', () => edit(null, again), 'main')), // prettier-ignore
    h(
      'p',
      { className: 'hint' },
      'Процессууд дууддаг системүүд: GovStack-ийн өөр блок, танай дотоод систем. Түлхүүрийг шифрлэж хадгалах бөгөөд дахин харуулахгүй.',
    ),
    table(
      ['Нэр', 'Тайлбар', 'Хаяг', 'Толгой', 'Өөрчилсөн', ''],
      all.map((c) =>
        cells(
          button(c.name, () => edit(c, again), 'link'),
          c.description,
          c.url,
          c.headers.join(', '),
          when(c.changedAt),
          sure('Устгах', async () => {
            await api(`/v1/connections/${encodeURIComponent(c.name)}`, 'DELETE');
            await again();
          }),
        ),
      ),
      'Холболт',
    ),
  );
}

function edit(c, then) {
  const name = input(c?.name, { required: true, readOnly: !!c, pattern: '[A-Za-z_][A-Za-z0-9_.\\-]{0,99}' });
  const about = input(c?.description);
  const url = input(c?.url || 'https://', { type: 'url', required: true });
  const headers = area('', { rows: 3 });
  dialog(
    c ? c.name : 'Холболт нэмэх',
    [
      labelled('Нэр', name, 'Латин үсэг, тоо, зураас.'),
      labelled('Тайлбар', about),
      labelled('Хаяг', url),
      labelled(
        'Толгой',
        headers,
        c ? `Мөр бүрд нэг. Хоосон бол одоогийнх нь үлдэнэ: ${c.headers.join(', ') || 'алга'}.` : 'Мөр бүрд нэг, жишээ нь Authorization: Bearer …',
      ),
    ],
    async () => {
      const lines = headers.value.split('\n').filter((l) => l.trim());
      const body = { description: about.value, url: url.value };
      if (lines.length || !c)
        body.headers = Object.fromEntries(
          lines.map((l) => {
            const i = l.indexOf(':');
            if (i < 1) throw new Error('Толгойг Нэр: утга гэж бичнэ.');
            return [l.slice(0, i).trim(), l.slice(i + 1).trim()];
          }),
        );
      await api(`/v1/connections/${encodeURIComponent(name.value)}`, 'PUT', body);
      await then();
    },
  );
}

const ends = { completed: 'дууссаны дараа', failed: 'гацсаны дараа', both: 'дууссан ч, гацсан ч' };

export async function triggers(show) {
  const [{ triggers: all }, { processes }] = await Promise.all([api('/v1/triggers'), api('/v1/processes')]);
  const again = () => triggers(show);
  const called = new Map(processes.map((p) => [p.key, p.name]));
  const what = (t) =>
    ({
      timer: t.every || when(t.at) || t.at,
      message: `мессеж ирэхэд: ${t.name}`,
      signal: `дохио ирэхэд: ${t.name}`,
      after: `${called.get(t.name) || t.name} ${ends[t.on]}`,
    })[t.kind];
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Эхлүүлэгч'), processes.length > 0 && button('Эхлүүлэгч нэмэх', () => trigger(null, processes, again), 'main')), // prettier-ignore
    h('p', { className: 'hint' }, 'Процессыг товлосон цагт, эсвэл өөр процессын дараа өөрөө эхлүүлнэ. Зураг дээрээс ирснийг зурагт нь өөрчилнө.'),
    table(
      ['Процесс', 'Хэзээ', 'Дараагийн', 'Сүүлийн', ''],
      all.map((t) =>
        cells(
          t.element ? called.get(t.process) : button(called.get(t.process), () => trigger(t, processes, again), 'link'),
          what(t) + (t.enabled ? '' : ' (унтраасан)'),
          when(t.nextAt),
          [when(t.lastAt), t.lastError && h('p', { className: 'failed' }, t.lastError)],
          t.element
            ? 'зургаас'
            : sure('Устгах', async () => {
                await api(`/v1/triggers/${t.id}`, 'DELETE');
                await again();
              }),
        ),
      ),
      'Эхлүүлэгч',
    ),
  );
}

function trigger(t, processes, then) {
  const all = processes.map((p) => [p.key, p.name]);
  const process = select(all, t?.process || all[0][0]);
  const kind = select([['every', 'Давтан'], ['at', 'Нэг удаа'], ['after', 'Өөр процессын дараа']], !t || t.every ? 'every' : t.at ? 'at' : 'after'); // prettier-ignore
  const every = input(t?.every || '0 9 * * 1-5');
  const at = input(t?.at || '', { type: 'datetime-local' });
  const after = select(all, t?.name || all[0][0]);
  const on = select(Object.entries(ends), t?.on || 'completed');
  const values = area((t?.values || []).map((v) => `${v.name} = ${v.value}`).join('\n'), { rows: 3 });
  const enabled = check(t?.enabled ?? true);
  const parts = {
    every: labelled('Давтамж', every, 'Минут, цаг, өдөр, сар, гараг: 0 9 * * 1-5 нь ажлын өдрүүдэд 9 цагт. Эсвэл R/PT1H нь цаг тутам.'),
    at: labelled('Хэзээ', at),
    after: h('div', {}, labelled('Аль процессын дараа', after), labelled('Ямар үед', on)),
  };
  const only = () => {
    for (const [k, el] of Object.entries(parts)) el.hidden = k !== kind.value;
  };
  kind.addEventListener('change', only);
  only();
  dialog(
    t ? 'Эхлүүлэгч' : 'Эхлүүлэгч нэмэх',
    [
      labelled('Эхлэх процесс', process),
      labelled('Хэзээ эхлэх', kind),
      Object.values(parts),
      labelled('Өгөх утга', values, 'Мөр бүрд нэр = илэрхийлэл. Өөр процессын дараа бол түүний утгыг нэрээр нь авна.'),
      labelled('Асаалттай', enabled),
    ],
    async () => {
      const body = {
        process: process.value,
        enabled: enabled.checked,
        values: values.value
          .split('\n')
          .filter((l) => l.trim())
          .map((l) => {
            const i = l.indexOf('=');
            if (i < 1) throw new Error('Утгыг нэр = илэрхийлэл гэж бичнэ.');
            return { name: l.slice(0, i).trim(), value: l.slice(i + 1).trim() };
          }),
      };
      if (kind.value === 'after') Object.assign(body, { after: after.value, on: on.value });
      else if (kind.value === 'at') body.at = at.value && new Date(at.value).toISOString();
      else body.every = every.value.trim();
      await api(`/v1/triggers${t ? `/${t.id}` : ''}`, t ? 'PUT' : 'POST', body);
      await then();
    },
  );
}

const scim = (path, method, body) => api(`/scim/v2${path}`, method, body);

export async function people(show) {
  const [{ Resources: all, totalResults: count }, { Resources: groups }] = await Promise.all([scim('/Users?count=200'), scim('/Groups?count=200')]);
  const again = () => people(show);
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Хүмүүс'), button('Хүн нэмэх', () => person(null, groups, again), 'main'), button('Бүлэг нэмэх', () => group(null, again))), // prettier-ignore
    h(
      'p',
      { className: 'hint' },
      'Хүний даалгавар болон процесс эхлүүлэх эрхийг бүлгээр өгнө. Хэрэглэгч удирддаг систем эдгээрийг SCIM 2.0-оор (/scim/v2) өөрөө шинэчилж болно.',
    ),
    count > all.length && h('p', { className: 'hint' }, `${count}-аас эхний ${all.length} хүн.`),
    table(
      ['Хэрэглэгчийн нэр', 'Нэр', 'Бүлэг', 'Төлөв', ''],
      all.map((p) =>
        cells(
          button(p.userName, () => person(p, groups, again), 'link'),
          p.displayName || '',
          p.groups.map((g) => g.display).join(', '),
          p.active ? pill('идэвхтэй', 'good') : pill('идэвхгүй'),
          sure('Устгах', async () => {
            await scim(`/Users/${p.id}`, 'DELETE');
            await again();
          }),
        ),
      ),
      'Хүмүүс',
    ),
    h('h3', {}, 'Бүлэг'),
    table(
      ['Нэр', 'Гишүүд', ''],
      groups.map((g) =>
        cells(
          button(g.displayName, () => group(g, again), 'link'),
          g.members.map((m) => m.display).join(', '),
          sure('Устгах', async () => {
            await scim(`/Groups/${g.id}`, 'DELETE');
            await again();
          }),
        ),
      ),
      'Бүлэг',
    ),
  );
}

function person(p, groups, then) {
  const name = input(p?.userName, { required: true, maxLength: 200 });
  const shown = input(p?.displayName);
  const active = check(p?.active ?? true);
  const had = p ? p.groups.map((g) => g.value) : [];
  const which = many('Бүлэг', groups.map((g) => [g.id, g.displayName]), had); // prettier-ignore
  dialog(
    p ? p.userName : 'Хүн нэмэх',
    [
      labelled('Хэрэглэгчийн нэр', name, 'Дууддаг систем хүнийг энэ нэрээр нь хэлнэ.'),
      labelled('Нэр', shown),
      labelled('Идэвхтэй', active),
      groups.length > 0 && which.el,
    ],
    async () => {
      const body = p
        ? { Operations: [{ op: 'replace', value: { userName: name.value, displayName: shown.value, active: active.checked } }] }
        : { userName: name.value, displayName: shown.value, active: active.checked };
      const { id } = await scim(p ? `/Users/${p.id}` : '/Users', p ? 'PATCH' : 'POST', body);
      const now = which.value();
      for (const g of groups) {
        if (now.includes(g.id) === had.includes(g.id)) continue;
        const op = now.includes(g.id) ? { op: 'add', path: 'members', value: [{ value: id }] } : { op: 'remove', path: `members[value eq "${id}"]` };
        await scim(`/Groups/${g.id}`, 'PATCH', { Operations: [op] });
      }
      await then();
    },
  );
}

function group(g, then) {
  const name = input(g?.displayName, { required: true, maxLength: 200 });
  dialog(g ? g.displayName : 'Бүлэг нэмэх', [labelled('Нэр', name, 'Таслалгүй. Процессын зураг дээр энэ нэрээр нь заана.')], async () => {
    if (g) await scim(`/Groups/${g.id}`, 'PATCH', { Operations: [{ op: 'replace', path: 'displayName', value: name.value }] });
    else await scim('/Groups', 'POST', { displayName: name.value });
    await then();
    say('');
  });
}
