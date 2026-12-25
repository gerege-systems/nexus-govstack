// What services need around them: other systems, lists to choose from,
// institutions, people, and the block's own settings.
import {
  api,
  area,
  button,
  cells,
  check,
  dialog,
  h,
  inLang,
  input,
  labelled,
  many,
  pairsText,
  parsed,
  pill,
  readPairs,
  say,
  select,
  sure,
  table,
  when,
} from './ui.js';

export async function connections(show) {
  const { connections: all } = await api('/v1/connections');
  const again = () => connections(show);
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Холболт'), button('Холболт нэмэх', () => edit(null, again), 'main')), // prettier-ignore
    h(
      'p',
      { className: 'hint' },
      'Үйлчилгээний үйлдлүүд дууддаг системүүд. Түлхүүрийг шифрлэж хадгалах бөгөөд дахин харуулахгүй. Туршилтын өргөдөл зөвхөн «нэр-test» нэртэй холболтыг дуудна.',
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

const scim = (path, method, body) => api(`/scim/v2${path}`, method, body);

export async function people(show) {
  const [{ Resources: all, totalResults: count }, { Resources: groups }] = await Promise.all([scim('/Users?count=200'), scim('/Groups?count=200')]);
  const again = () => people(show);
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Хүмүүс'), button('Хүн нэмэх', () => person(null, groups, again), 'main'), button('Бүлэг нэмэх', () => group(null, again))), // prettier-ignore
    h(
      'p',
      { className: 'hint' },
      'Өргөдлийг алхам бүрийн бүлгийн ажилтнууд шийдвэрлэнэ. Ажилтны хэрэглэгчийн нэр нь Nexus-т нэвтэрдэг имэйл хаяг нь байна. Хэрэглэгч удирддаг систем эдгээрийг SCIM 2.0-оор (/scim/v2) өөрөө шинэчилж болно.',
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
    [labelled('Хэрэглэгчийн нэр', name, 'Nexus-т нэвтэрдэг имэйл хаяг.'), labelled('Нэр', shown), labelled('Идэвхтэй', active), groups.length > 0 && which.el],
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
  dialog(g ? g.displayName : 'Бүлэг нэмэх', [labelled('Нэр', name, 'Таслалгүй. Үйлчилгээний алхам дээр энэ нэрээр нь заана.')], async () => {
    if (g) await scim(`/Groups/${g.id}`, 'PATCH', { Operations: [{ op: 'replace', path: 'displayName', value: name.value }] });
    else await scim('/Groups', 'POST', { displayName: name.value });
    await then();
    say('');
  });
}

const both = (text) => (typeof text === 'string' ? { mn: text, en: '' } : { mn: text?.mn || text?.[''] || '', en: text?.en || '' });
const twice = (what, text) => {
  const at = both(text);
  const mn = input(at.mn, { required: true });
  const en = input(at.en);
  const value = () => (en.value.trim() ? { mn: mn.value.trim(), en: en.value.trim() } : mn.value.trim());
  return { el: h('div', { className: 'pair' }, labelled(`${what} (монгол)`, mn), labelled(`${what} (англи)`, en)), value };
};

export async function catalogs(show) {
  const { catalogs: all } = await api('/v1/catalogs');
  const again = () => catalogs(show);
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Жагсаалт'), button('Жагсаалт нэмэх', () => catalog(null, again), 'main')), // prettier-ignore
    h('p', { className: 'hint' }, 'Аймаг, сум, үйл ажиллагааны төрөл зэрэг олон үйлчилгээнд хэрэглэх сонголтууд.'),
    table(
      ['Код', 'Нэр', 'Сонголт', ''],
      all.map((c) =>
        cells(
          button(c.name, () => catalog(c, again), 'link'),
          inLang(c.title, 'mn'),
          c.options.length,
          sure('Устгах', async () => {
            await api(`/v1/catalogs/${c.name}`, 'DELETE');
            await again();
          }),
        ),
      ),
      'Жагсаалтууд',
    ),
  );
}

// Choices are written one on a line: value = Mongolian | English.
export const optionsText = (all) =>
  (all || [])
    .map((o) => {
      const t = both(o.label);
      return `${o.value} = ${t.mn}${t.en ? ` | ${t.en}` : ''}`;
    })
    .join('\n');
export const readOptions = (text) =>
  readPairs(text).map((p) => {
    const [mn, en] = p.value.split('|').map((x) => x.trim());
    return { value: p.name, label: en ? { mn, en } : mn || p.name };
  });
export const optionsHint = 'Мөр бүрд нэг: утга = Монгол нэр | English name. Утга нь өгөгдөлд хадгалагдана.';

function catalog(c, then) {
  const name = input(c?.name, { required: true, readOnly: !!c, pattern: '[A-Za-z_][A-Za-z0-9_]{0,99}' });
  const title = twice('Нэр', c?.title);
  const options = area(optionsText(c?.options), { rows: 12, required: true });
  dialog(
    c ? c.name : 'Жагсаалт нэмэх',
    [labelled('Код', name, 'Латин үсэг, тоо, доогуур зураас.'), title.el, labelled('Сонголтууд', options, optionsHint)],
    async () => {
      await api(`/v1/catalogs/${name.value}`, 'PUT', { title: title.value(), options: readOptions(options.value) });
      await then();
    },
  );
}

export async function institutions(show) {
  const { institutions: all } = await api('/v1/institutions');
  const again = () => institutions(show);
  const called = new Map(all.map((i) => [i.id, inLang(i.name, 'mn')]));
  show(
    h('div', { className: 'row' }, h('h2', {}, 'Байгууллага'), button('Байгууллага нэмэх', () => institution(null, all, again), 'main')), // prettier-ignore
    h('p', { className: 'hint' }, 'Бүртгэл, зөвшөөрлийг хариуцдаг яам, агентлаг, газар. Иргэнд хэн шийдвэрлэж байгааг харуулна.'),
    table(
      ['Нэр', 'Код', 'Харьяа', ''],
      all.map((i) =>
        cells(
          button(called.get(i.id), () => institution(i, all, again), 'link'),
          i.id,
          called.get(i.parent) || '',
          sure('Устгах', async () => {
            await api(`/v1/institutions/${i.id}`, 'DELETE');
            await again();
          }),
        ),
      ),
      'Байгууллагууд',
    ),
  );
}

function institution(i, all, then) {
  const id = input(i?.id, { required: true, readOnly: !!i, pattern: '[a-z0-9][a-z0-9\\-]{0,99}' });
  const name = twice('Нэр', i?.name);
  const parent = select([['', 'Дээд байгууллагагүй'], ...all.filter((x) => x.id !== i?.id).map((x) => [x.id, inLang(x.name, 'mn')])], i?.parent || '');
  dialog(
    i ? inLang(i.name, 'mn') : 'Байгууллага нэмэх',
    [labelled('Код', id, 'Жижиг латин үсэг, тоо, зураас.'), name.el, labelled('Харьяа', parent)],
    async () => {
      await api(`/v1/institutions/${id.value}`, 'PUT', { name: name.value(), parent: parent.value || null });
      await then();
    },
  );
}

export async function settings(show) {
  const [{ settings: s, address, redirectUri, publicKey }, { connections: known }] = await Promise.all([api('/v1/settings'), api('/v1/connections')]);
  const which = (now) => select([['', 'Сонгоно уу'], ...known.map((c) => [c.name, c.name])], now || '');
  const number = (value, more) => h('input', { type: 'number', value, required: true, ...more });
  const logDays = number(s.logDays, { min: 30, max: 36500 });
  const draftDays = number(s.draftDays, { min: 1, max: 3650 });

  const issuer = input(s.signIn?.issuer, { type: 'url' });
  const client = input(s.signIn?.clientId);
  const scope = input(s.signIn?.scope || 'openid profile email phone');

  const p = s.payment;
  const bank = which(p?.connection);
  const path = input(p?.path);
  const send = area(pairsText(p?.send), { rows: 5 });
  const url = input(p?.url);
  const reference = input(p?.reference);
  const checkPath = input(p?.checkPath);
  const paid = input(p?.paid);
  const failed = input(p?.failed);

  const notify = which(s.notify?.connection);
  const channel = select([['email', 'имэйл'], ['sms', 'SMS']], s.notify?.channel || 'email'); // prettier-ignore

  show(
    h('h2', {}, 'Тохиргоо'),
    h(
      'form',
      {
        onsubmit: async () => {
          const body = { logDays: Number(logDays.value), draftDays: Number(draftDays.value) };
          if (issuer.value.trim()) body.signIn = { issuer: issuer.value.trim(), clientId: client.value.trim(), scope: scope.value.trim() };
          if (bank.value)
            body.payment = {
              connection: bank.value,
              path: path.value.trim(),
              send: readPairs(send.value),
              url: url.value.trim(),
              reference: reference.value.trim(),
              checkPath: checkPath.value.trim(),
              paid: paid.value.trim(),
              failed: failed.value.trim(),
            };
          if (notify.value) body.notify = { connection: notify.value, channel: channel.value };
          await api('/v1/settings', 'PUT', body);
          await settings(show);
          say('Хадгаллаа.');
        },
      },
      h('h3', {}, 'Иргэн нэвтрэх'),
      address
        ? h('p', {}, 'Портал: ', h('a', { href: `${address}/portal`, target: '_blank', rel: 'noopener' }, `${address}/portal`))
        : h('p', { className: 'failed' }, 'Блокийн хаягийг (REGISTRATION_ADDRESS) тохируулаагүй тул портал дээр нэвтэрч чадахгүй.'),
      h('p', { className: 'hint' }, 'Identity блок, эсвэл OpenID Connect дэмждэг өөр систем. Тэнд доорх буцах хаяг, нийтийн түлхүүрийг бүртгүүлнэ.'),
      labelled('Нэвтрэлтийн системийн хаяг', issuer, 'Жишээ нь https://identity.example.mn. Хоосон бол нэвтрэлтгүй.'),
      labelled('Үйлчлүүлэгчийн код (client id)', client),
      labelled('Авах мэдээлэл (scope)', scope),
      redirectUri && [
        labelled('Буцах хаяг', input(redirectUri, { readOnly: true })),
        labelled('Нийтийн түлхүүр (JWK)', area(JSON.stringify(publicKey), { readOnly: true, rows: 3 })),
      ],
      h('h3', {}, 'Онлайн төлбөр'),
      h(
        'p',
        { className: 'hint' },
        'Төлбөрийн системээс нэхэмжлэх авч, төлсөн эсэхийг асуух арга. Томьёонд payment болон хариуг нь answer гэж уншина. Холболт сонгоогүй бол хураамжийг ажилтан дээр төлнө.',
      ),
      labelled('Холболт', bank),
      labelled('Нэхэмжлэх үүсгэх зам (POST)', path, 'Жишээ нь /v1/invoices'),
      labelled('Илгээх утга', send, 'Мөр бүрд нэр = томьёо. Жишээ нь amount = payment.amount. Мөн payment.id, currency, description, returnUrl, notifyUrl.'),
      labelled('Төлөх хуудасны хаяг', url, 'Хариунаас: answer.url'),
      labelled('Нэхэмжлэхийн дугаар', reference, 'Хариунаас: answer.id'),
      labelled('Шалгах зам (GET)', checkPath, 'Жишээ нь /v1/invoices/{payment.reference}'),
      labelled('Төлсөн гэж үзэх нөхцөл', paid, 'Жишээ нь answer.status = "PAID"'),
      labelled('Бүтэлгүйтсэн гэж үзэх нөхцөл', failed, 'Заавал биш.'),
      h('h3', {}, 'Мэдэгдэл'),
      h('p', { className: 'hint' }, 'Өргөдлийн төлөв өөрчлөгдөхөд Messaging блокоор мэдэгдэнэ.'),
      labelled('Messaging блокийн холболт', notify),
      labelled('Суваг', channel),
      h('h3', {}, 'Хадгалах хугацаа'),
      labelled('Лог, хоног', logDays),
      labelled('Хөндөөгүй ноорог өргөдөл, хоног', draftDays),
      h('button', { type: 'submit' }, 'Хадгалах'),
    ),
  );
}
