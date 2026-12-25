// The fields of a registry, as an analyst describes them.
import { api, area, button, check, dialog, h, inOrder, input, labelled, parsed, save, select, table, cells, when } from './ui.js';

// What people call a field, and what the schema does.
const types = [
  ['string', 'Текст'],
  ['number', 'Тоо'],
  ['integer', 'Бүхэл тоо'],
  ['boolean', 'Тийм эсвэл үгүй'],
  ['string:date', 'Огноо'],
  ['string:time', 'Цаг'],
  ['string:date-time', 'Огноо, цаг'],
  ['string:email', 'И-мэйл'],
  ['string:uri', 'Веб хаяг'],
  ['string:uuid', 'UUID'],
  ['string:file', 'Файл'],
  ['object:geo-point', 'Байршил'],
  ['object:json', 'Чөлөөт бүтэц (JSON)'],
  ['object', 'Бүлэг талбар'],
  ['array:string', 'Текстийн жагсаалт'],
  ['array:number', 'Тооны жагсаалт'],
  ['array:object', 'Давтагдах бүлэг'],
];

const kindOf = (f) => (f.type === 'array' ? `array:${f.items?.type || 'string'}` : f.format ? `${f.type}:${f.format}` : f.type);
const nameOf = (f) => types.find(([k]) => k === kindOf(f))?.[1] || kindOf(f);
const groupOf = (f) => (f.type === 'object' && !f.format ? f : f.type === 'array' && f.items?.type === 'object' ? f.items : null);

const flags = [
  ['primaryKey', 'Үндсэн түлхүүр', 'Бичлэгийг таньдаг, давтагдахгүй утга.'],
  ['unique', 'Давтагдахгүй', ''],
  ['readOnly', 'Зөвхөн уншина', 'Зөвхөн автомат утга бичнэ.'],
  ['personalData', 'Хувийн мэдээлэл', 'Хэн уншсаныг талбараар нь бүртгэнэ.'],
  ['personalDataId', 'Хүний дугаар', 'Бичлэг хэний тухай болохыг заана. Тэр хүн хэн үзсэнийг харна.'],
  ['secret', 'Нууц', 'Шифрлэж хадгална. Бүртгэлийн түлхүүртэй нь л харна.'],
];

export function schemaView(view, d, go) {
  // The draft is worked on here, and sent whole.
  const draft = structuredClone(d.draft);
  const arrange = (group) => {
    group.properties = Object.fromEntries(inOrder(group.properties));
    for (const f of Object.values(group.properties)) if (groupOf(f)) arrange(groupOf(f));
  };
  arrange(draft);
  let dirty = false;

  const store = async () => {
    await api(`/v1/databases/${d.code}/schema`, 'PUT', draft);
    dirty = false;
  };

  const lines = (group, depth) =>
    Object.entries(group.properties || {}).flatMap(([name, f]) => {
      const inside = groupOf(f);
      const marks = [
        group.required?.includes(name) && 'заавал',
        ...flags.map(([k, text]) => f[k] && text.toLowerCase()),
        f.link && `холбоос: ${f.link.database}`,
      ].filter(Boolean);
      const first = h(
        'td',
        { className: `in${Math.min(depth, 4)}` },
        button(name, () => edit(group, name), 'link'),
      );
      return [
        h(
          'tr',
          {},
          first,
          h('td', {}, f.title || ''),
          h('td', {}, nameOf(f)),
          h('td', {}, marks.join(', ')),
          h(
            'td',
            {},
            inside && button('Дотор нь нэмэх', () => edit(inside)),
            button('Хасах', () => {
              delete group.properties[name];
              if (group.required) group.required = group.required.filter((x) => x !== name);
              dirty = true;
              draw();
            }),
          ),
        ),
        ...(inside ? lines(inside, depth + 1) : []),
      ];
    });

  function edit(group, name) {
    group.properties ||= {};
    const f = name ? structuredClone(group.properties[name]) : { type: 'string' };
    const c = {
      name: input(name, { required: true, maxLength: 100 }),
      title: input(f.title),
      kind: select(types, kindOf(f)),
      required: check(name && group.required?.includes(name)),
      description: area(f.description, { rows: 2 }),
      example: input(f.example ?? ''),
      choices: area(
        (f.catalog || (f.enum || []).map((v) => ({ value: v, label: '' }))).map((x) => (x.label ? `${x.value} = ${x.label}` : x.value)).join('\n'),
        { rows: 3 },
      ),
      min: input(f.minimum ?? f.minLength ?? f.minItems ?? '', { inputMode: 'decimal' }),
      max: input(f.maximum ?? f.maxLength ?? f.maxItems ?? '', { inputMode: 'decimal' }),
      pattern: input(f.pattern),
      accept: input((f.accept || []).join(', ')),
      linkTo: input(f.link?.database),
      linkField: input(f.link?.field),
      linkDelete: select(
        [
          ['restrict', 'Нөгөөг нь устгуулахгүй'],
          ['cascade', 'Хамт устгана'],
          ['orphan', 'Шалгахгүй'],
        ],
        f.link?.onDelete || 'restrict',
      ),
      triggers: area(f.triggers ? JSON.stringify(f.triggers, null, 2) : '', { rows: 4 }),
      auto: input('', { placeholder: 'MN-{year}-{indexNoByCode}' }),
    };
    const marks = flags.map(([k, text, hint]) => [k, check(f[k]), text, hint]);
    dialog(
      name ? `Талбар: ${name}` : 'Шинэ талбар',
      [
        labelled('Нэр', c.name, 'API-д энэ нэрээр явна.'),
        labelled('Гарчиг', c.title, 'Хүн үзэх нэр.'),
        labelled('Төрөл', c.kind),
        labelled('Заавал бөглөнө', c.required),
        marks.map(([, box, text, hint]) => labelled(text, box, hint)),
        labelled('Тайлбар', c.description, 'API-ийн баримтад гарна.'),
        labelled('Жишээ', c.example),
        h(
          'details',
          {},
          h('summary', {}, 'Хязгаар, сонголт'),
          labelled('Сонголтууд', c.choices, 'Мөр бүрд нэг: утга, эсвэл утга = нэр.'),
          labelled('Доод хязгаар', c.min, 'Тоонд утга, текстэд урт, жагсаалтад тоо ширхэг.'),
          labelled('Дээд хязгаар', c.max),
          labelled('Хэлбэр', c.pattern, 'Бүх утгад таарах regular expression.'),
          labelled('Файлын төрөл', c.accept, 'Жишээ нь application/pdf, image/png.'),
        ),
        h(
          'details',
          {},
          h('summary', {}, 'Өөр бүртгэлтэй холбох'),
          labelled('Бүртгэлийн код', c.linkTo),
          labelled('Талбар', c.linkField, 'Давтагдахгүй талбар байна.'),
          labelled('Нөгөө бичлэгийг устгахад', c.linkDelete),
        ),
        h(
          'details',
          {},
          h('summary', {}, 'Автомат утга'),
          labelled('Хоосон үед өгөх утга', c.auto, '{indexNoByCode}, {code}, {uuid}, {year}, {date} эсвэл {Талбар} орж болно.'),
          labelled('Бүх дүрэм (JSON)', c.triggers),
        ),
      ],
      () => {
        const [type, more] = c.kind.value.split(':');
        const now = { id: kindOf(f) === c.kind.value ? f.id : undefined, type };
        if (type === 'array') {
          now.items =
            more === 'object'
              ? f.items?.type === 'object'
                ? f.items
                : { type: 'object', properties: {} }
              : { ...(f.items?.type === more ? f.items : {}), type: more };
        } else if (more) now.format = more;
        if (type === 'object' && !more) Object.assign(now, { properties: f.properties || {}, required: f.required });
        const word = (k, v) => v.trim() && (now[k] = v.trim());
        word('title', c.title.value);
        word('description', c.description.value);
        if (c.example.value !== '') now.example = ['number', 'integer'].includes(type) ? Number(c.example.value) : c.example.value;
        for (const [k, box] of marks) if (box.checked) now[k] = true;
        const choices = c.choices.value
          .split('\n')
          .map((x) => x.trim())
          .filter(Boolean)
          .map((x) => x.split(' = '));
        if (choices.some((x) => x[1])) now.catalog = choices.map(([value, label = value]) => ({ value, label }));
        else if (choices.length) now.enum = choices.map(([v]) => v);
        const limits = type === 'array' ? ['minItems', 'maxItems'] : type === 'string' ? ['minLength', 'maxLength'] : ['minimum', 'maximum'];
        [c.min, c.max].forEach((x, i) => {
          if (x.value.trim() === '') return;
          now[limits[i]] = Number(x.value);
          if (Number.isNaN(now[limits[i]])) throw new Error('Хязгаар тоо байна.');
        });
        word('pattern', c.pattern.value);
        if (c.accept.value.trim())
          now.accept = c.accept.value
            .split(',')
            .map((x) => x.trim())
            .filter(Boolean);
        if (c.linkTo.value.trim()) now.link = { database: c.linkTo.value.trim(), field: c.linkField.value.trim(), onDelete: c.linkDelete.value };
        const rules = parsed(c.triggers.value, 'Дүрэм') || [];
        if (c.auto.value) rules.push({ conditions: [{ logic: '==', value: '' }], actions: [{ type: 'set-value', value: c.auto.value }] });
        if (rules.length) now.triggers = rules;
        if (f.mask) now.mask = f.mask;

        const to = c.name.value.trim();
        if (to !== name && group.properties[to]) throw new Error('Ийм нэртэй талбар байна.');
        // The same place in the order, by another name.
        const all = Object.entries(group.properties);
        if (name) all[all.findIndex(([n]) => n === name)] = [to, now];
        else all.push([to, now]);
        group.properties = Object.fromEntries(all);
        if (group === draft && draft.relation) {
          for (const end of ['from', 'to']) if (draft.relation[end] === name) draft.relation[end] = to;
        }
        group.required = (group.required || []).filter((x) => x !== name && x !== to);
        if (c.required.checked) group.required.push(to);
        dirty = true;
        draw();
      },
      'Болсон',
    );
  }

  async function publish() {
    if (dirty) await store();
    const now = await api(`/v1/databases/${d.code}`);
    const breaking = now.changes.some((c) => c.breaking);
    const version = input('', { placeholder: 'өөрөө дугаарлана' });
    const accept = check(false);
    dialog(
      'Нийтлэх',
      [
        now.versions.length
          ? table(
              ['Талбар', 'Өөрчлөлт', ''],
              now.changes.map((c) => cells(c.field, c.change, c.breaking ? h('strong', { className: 'failed' }, 'нийцэхгүй') : '')),
              'Өмнөх хувилбараас ялгаатай нь',
            )
          : h('p', {}, 'Нийтэлмэгц өгөгдлийн API нь бэлэн болно. Нийтэлсэн хувилбар өөрчлөгдөхгүй.'),
        breaking && labelled('Өмнөх хувилбарыг ашигладаг системд нөлөөлөхийг мэдэж байна', accept),
        labelled('Хувилбар', version),
      ],
      async () => {
        await api(`/v1/databases/${d.code}/publish`, 'POST', { version: version.value || undefined, acceptBreaking: accept.checked });
        await go.open('records');
      },
      'Нийтлэх',
    );
  }

  // relation makes every record a line between two others.
  function relation() {
    const ends = Object.entries(draft.properties).filter(([, f]) => f.link && f.type !== 'array');
    const names = [['', 'Харилцаа биш'], ...ends.map(([n, f]) => [n, `${n}: ${f.link.database}`])];
    const from = select(names, draft.relation?.from || '');
    const to = select(names, draft.relation?.to || '');
    dialog(
      'Харилцаа',
      [
        h(
          'p',
          { className: 'hint' },
          'Бичлэг бүр нь хоёр бичлэгийг холбоно: хэн аль тээврийн хэрэгсэлтэй гэх мэт. Хоёр талбар нь холбоостой, заавал бөглөх байна.',
        ),
        labelled('Хэнээс', from),
        labelled('Хэн рүү', to),
      ],
      () => {
        if (!from.value !== !to.value) throw new Error('Хоёр талыг нь сонгоно уу.');
        if (from.value) draft.relation = { from: from.value, to: to.value };
        else delete draft.relation;
        dirty = true;
        draw();
      },
      'Болсон',
    );
  }

  function raw() {
    const json = area(JSON.stringify(draft, null, 2), { rows: 20 });
    dialog('Схем (JSON)', labelled('Схем', json), async () => {
      const now = parsed(json.value, 'Схем');
      await api(`/v1/databases/${d.code}/schema`, 'PUT', now);
      await go.open();
    });
  }

  function draw() {
    view.replaceChildren(
      h(
        'div',
        { className: 'row' },
        button('Талбар нэмэх', () => edit(draft), 'main'),
        dirty &&
          button(
            'Ноорог хадгалах',
            async () => {
              await store();
              await go.open();
            },
            'main',
          ),
        button('Нийтлэх', publish, 'main'),
        button('Харилцаа', relation),
        button('JSON', raw),
        button('YAML татах', () => save(`/v1/databases/${d.code}/schema?format=yaml`, `${d.code}.yaml`)),
      ),
      dirty ? h('p', { className: 'failed' }, 'Хадгалаагүй өөрчлөлт байна.') : '',
      draft.relation ? h('p', { className: 'hint' }, `Бичлэг бүр нь ${draft.relation.from}, ${draft.relation.to} хоёрын харилцаа.`) : '',
      table(['Нэр', 'Гарчиг', 'Төрөл', 'Онцлог', ''], lines(draft, 0), 'Ноорог схемийн талбарууд'),
      h('h3', {}, 'Хувилбарууд'),
      table(
        ['Хувилбар', 'Нийтэлсэн', 'Хэн', 'Төлөв'],
        d.versions.map((v) => cells(v.version, when(v.publishedAt), v.publishedBy, v.disabled ? 'унтраасан' : 'ажиллаж байна')),
        'Хувилбарууд',
      ),
    );
  }
  draw();
}
