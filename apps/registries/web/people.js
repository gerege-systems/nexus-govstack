// People, their groups, and the roles that rights are given by.
import { api, area, button, check, dialog, h, input, labelled, many, select, sure, table, cells } from './ui.js';
import { serviceText, services } from './manage.js';

const scim = (path, method, body) => api(`/scim/v2${path}`, method, body);

const personal = { show: 'бүтнээр', mask: 'далдалж', hide: 'харуулахгүй' };

export async function peopleView(show) {
  const [{ Resources: all, totalResults: count }, { Resources: groups }, { roles }] = await Promise.all([
    scim('/Users?count=200'),
    scim('/Groups?count=200'),
    api('/v1/roles'),
  ]);
  const again = () => peopleView(show);
  const part = (title, ...buttons) => h('div', { className: 'row' }, h('h3', {}, title), buttons);
  show(
    h('h2', {}, 'Хүн, бүлэг, загвар'),
    h(
      'p',
      { className: 'hint' },
      'Бүртгэл бүрийн Хандах эрх хэсэгт эдгээрт эрх өгнө. Хэрэглэгч удирддаг систем хүн, бүлгийг SCIM 2.0-оор (/scim/v2) өөрөө шинэчилж болно.',
    ),
    part(
      'Хүн',
      button('Хүн нэмэх', () => person(null, groups, again), 'main'),
    ),
    count > all.length ? h('p', { className: 'hint' }, `${count}-аас эхний ${all.length} хүн.`) : '',
    table(
      ['Хэрэглэгчийн нэр', 'Нэр', 'Бүлэг', 'Төлөв', ''],
      all.map((p) =>
        cells(
          button(p.userName, () => person(p, groups, again), 'link'),
          p.displayName || '',
          p.groups.map((g) => g.display).join(', '),
          h('span', { className: p.active ? 'pill good' : 'pill' }, p.active ? 'идэвхтэй' : 'идэвхгүй'),
          sure('Устгах', async () => {
            await scim(`/Users/${p.id}`, 'DELETE');
            await again();
          }),
        ),
      ),
      'Хүн',
    ),
    part(
      'Бүлэг',
      button('Бүлэг нэмэх', () => group(null, again), 'main'),
    ),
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
    part(
      'Эрхийн загвар',
      button('Загвар нэмэх', () => role(null, again), 'main'),
    ),
    table(
      ['Нэр', 'Үйлчилгээ', 'Хувийн мэдээлэл', 'Ашигласан', ''],
      roles.map((r) =>
        cells(
          button(r.name, () => role(r, again), 'link'),
          r.services.map(serviceText).join(', '),
          personal[r.personal],
          String(r.grants),
          sure('Устгах', async () => {
            await api(`/v1/roles/${r.code}`, 'DELETE');
            await again();
          }),
        ),
      ),
      'Эрхийн загвар',
    ),
  );
}

function person(p, groups, then) {
  const name = input(p?.userName, { required: true, maxLength: 200 });
  const shown = input(p?.displayName);
  const number = input(p?.externalId, { maxLength: 200 });
  const active = check(p?.active ?? true);
  const had = p ? p.groups.map((g) => g.value) : [];
  const which = many(
    'Бүлэг',
    groups.map((g) => [g.id, g.displayName]),
    had,
  );
  dialog(
    p ? p.userName : 'Хүн нэмэх',
    [
      labelled('Хэрэглэгчийн нэр', name, 'Платформ дээр нэвтэрдэг бол и-мэйл хаяг нь. Өөр системээс ханддаг бол тэр системийн хэлдэг нэр.'),
      labelled('Нэр', shown),
      labelled('Гаднах дугаар', number, 'Иргэний үнэмлэхээр нэвтрэхэд энэ дугаараар танина.'),
      labelled('Идэвхтэй', active),
      groups.length > 0 && which.el,
    ],
    async () => {
      const value = { userName: name.value, displayName: shown.value, externalId: number.value, active: active.checked };
      const { id } = await scim(p ? `/Users/${p.id}` : '/Users', p ? 'PATCH' : 'POST', p ? { Operations: [{ op: 'replace', value }] } : value);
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
  dialog(g ? g.displayName : 'Бүлэг нэмэх', [labelled('Нэр', name, 'Таслалгүй.')], async () => {
    if (g) await scim(`/Groups/${g.id}`, 'PATCH', { Operations: [{ op: 'replace', path: 'displayName', value: name.value }] });
    else await scim('/Groups', 'POST', { displayName: name.value });
    await then();
  });
}

function role(r, then) {
  const code = input(r?.code, { required: true, disabled: !!r, pattern: '[a-z][a-z0-9\\-]{0,39}' });
  const name = input(r?.name, { required: true, maxLength: 300 });
  const description = area(r?.description, { rows: 2 });
  const which = many('Үйлчилгээ', Object.entries(services), r?.services || []);
  const seen = select(Object.entries(personal), r?.personal || 'show');
  dialog(
    r ? r.name : 'Загвар нэмэх',
    [
      r && h('p', { className: 'hint' }, `Өөрчлөлт нь энэ загвартай ${r.grants} эрхэд шууд үйлчилнэ.`),
      labelled('Нэр', name),
      labelled('Код', code, 'Латин жижиг үсэг, тоо, зураас.'),
      labelled('Тайлбар', description),
      which.el,
      labelled('Хувийн мэдээллийг', seen),
    ],
    async () => {
      const body = { name: name.value, description: description.value, services: which.value(), personal: seen.value };
      await api(`/v1/roles/${encodeURIComponent(code.value)}`, 'PUT', body);
      await then();
    },
  );
}
