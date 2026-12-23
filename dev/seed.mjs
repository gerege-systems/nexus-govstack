#!/usr/bin/env node
// Sample data for dev/local.sh, all of it through the APIs that anybody uses:
// node dev/seed.mjs .dev identity:8090 messaging:8091 …
// A block that has its data (.dev/keys/NAME.seeded) is left as it is. The
// people, companies and numbers are made up.
import { existsSync, readFileSync, writeFileSync } from 'node:fs';

const [dev, ...blocks] = process.argv.slice(2);
const platform = 'http://localhost:8080';
const port = Object.fromEntries(blocks.map((b) => b.split(':')));
const address = (block) => `http://127.0.0.1:${port[block]}`;
const key = (block) => readFileSync(`${dev}/keys/${block}`, 'utf8').trim();

async function send(method, url, body, headers) {
  const res = await fetch(url, { method, headers: { 'Content-Type': 'application/json', ...headers }, body: body && JSON.stringify(body) });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${url} answered ${res.status}: ${text}`);
  return { res, body: text.startsWith('{') || text.startsWith('[') ? JSON.parse(text) : text };
}
const at = (block, person) => async (method, path, body, more) =>
  (await send(method, address(block) + path, body, { Authorization: `Bearer ${key(block)}`, ...(person && { [person[0]]: person[1] }), ...more })).body;

const wait = (ms) => new Promise((done) => setTimeout(done, ms));

// A page of a PDF with some text.
function pdf(text) {
  const stream = `BT /F1 18 Tf 72 720 Td (${text}) Tj ET`;
  const objects = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
    `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
  ];
  let out = '%PDF-1.7\n';
  const places = objects.map((o, n) => {
    const place = out.length;
    out += `${n + 1} 0 obj\n${o}\nendobj\n`;
    return `${String(place).padStart(10, '0')} 00000 n \n`;
  });
  const start = out.length;
  out += `xref\n0 6\n0000000000 65535 f \n${places.join('')}trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n${start}\n%%EOF\n`;
  return Buffer.from(out, 'latin1').toString('base64');
}

// Staff of a block, each in one group.
async function staff(api, people) {
  for (const [userName, displayName, group] of people) {
    const { id } = await api('POST', '/scim/v2/Users', { userName, displayName, active: true });
    await api('POST', '/scim/v2/Groups', { displayName: group, members: [{ value: id }] });
  }
}

const seeds = {
  // Two sign-ins' worth of questions; the made-up people answer by themselves.
  async identity() {
    const api = at('identity');
    for (const [individualId, purpose, atLeast] of [
      ['05a5eecd-8b70-480d-9662-b2e63e4bafdb', 'Насанд хүрсэн эсэхийг шалгах', 18],
      ['100000000001', 'Ахмадын хөнгөлөлт', 60],
    ]) {
      await api('POST', '/verifications', { individualId, purpose, checks: [{ attribute: 'age', atLeast }] });
    }
  },

  async messaging() {
    const api = at('messaging');
    const messages = [
      ['Таны өргөдөл бүртгэгдлээ', 'Өргөдлийг 3 хоногт шийдвэрлэнэ.', ['bat@example.mn']],
      ['Гэрчилгээ бэлэн боллоо', 'Порталаас татаж авна уу.', ['oyunaa@example.mn']],
      ['Засварын мэдэгдэл', 'Бямба гаригт 02:00-04:00 цагт үйлчилгээ түр зогсоно.', ['saraa@example.mn', 'temuulen@example.mn']],
    ];
    for (const [n, [title, body, to]] of messages.entries()) {
      await api('POST', '/v1/messages', {
        transaction_id: `sample-${n + 1}`,
        channel: 'email',
        content: { title, body },
        recipients: to.map((address) => ({ address })),
      });
    }
    await api('POST', '/v1/messages', {
      transaction_id: 'sample-later',
      channel: 'email',
      content: { title: 'Татварын тайлангийн сануулга', body: 'Тайлангаа хугацаанд нь илгээнэ үү.' },
      recipients: [{ address: 'bat@example.mn' }],
      send_at: new Date(Date.now() + 7 * 24 * 3600 * 1000).toISOString(),
    });
  },

  async consent() {
    const api = at('consent');
    const agreements = [];
    for (const [purpose, name, sensitivity, category] of [
      ['Үзлэгийн цагийг тань сануулах', 'phone', 'personal', 'contact'],
      ['Судалгаанд нэргүйгээр ашиглах', 'diagnosis', 'sensitive', 'health'],
    ]) {
      const made = await api('POST', '/config/data-agreement/', {
        dataAgreement: {
          version: '1.0', active: true, forgettable: true, purpose, lawfulBasis: 'consent', dpia: 'DPIA 2026/14',
          controller: { name: 'Хотын эмнэлэг', url: 'https://clinic.example.mn' },
          dataAttributes: [{ name, sensitivity, category }],
          policy: { name: 'Нууцлалын бодлого', version: '1.0', url: 'https://clinic.example.mn/privacy/1.0' },
        },
      }); // prettier-ignore
      agreements.push(made.dataAgreement.id);
    }
    for (const [n, answers] of [[true, true], [true, false], [true]].entries()) {
      const { individual } = await api('POST', '/service/individual/', { individual: { externalId: `AA0000000${n + 1}`, externalIdType: 'civil' } });
      for (const [i, yes] of answers.entries()) {
        await api('POST', `/service/individual/record/data-agreement/${agreements[i]}/?optIn=${yes}`, undefined, { 'X-ConsentBB-IndividualId': individual.id });
      }
    }
  },

  async esignature() {
    const api = at('esignature');
    for (const [individualId, title, text] of [
      ['100000000001', 'Түрээсийн гэрээ', 'Lease agreement'],
      ['100000000002', 'Хөдөлмөрийн гэрээ', 'Employment contract'],
    ]) {
      await api('POST', '/v1/documents', { individualId, title, document: pdf(text), reason: 'Зөвшөөрч байна' });
    }
  },

  async registries() {
    const api = at('registries');
    const text = { type: 'string', maxLength: 100 };
    const number = (prefix) => ({
      type: 'string', primaryKey: true, readOnly: true,
      triggers: [{ conditions: [{ logic: '==', value: '' }], actions: [{ type: 'set-value', value: `${prefix}-{year}-{indexNoByCode}` }] }],
    }); // prettier-ignore
    const registries = [
      ['births', 'Төрөлтийн бүртгэл', 'restricted', ['Name', 'Mother'],
        { Number: number('B'), Name: text, Born: { type: 'string', format: 'date' }, Mother: { ...text, personalData: true, personalDataId: true } },
        [['Тэмүүжин', '2026-11-02', 'AA00000001'], ['Номин', '2026-11-19', 'AA00000002'], ['Анужин', '2026-12-05', 'AA00000003']]
          .map(([Name, Born, Mother]) => ({ Name, Born, Mother }))],
      ['vehicles', 'Тээврийн хэрэгслийн бүртгэл', 'restricted', ['Plate', 'Owner'],
        { Plate: { ...text, primaryKey: true }, Model: text, Year: { type: 'integer' }, Owner: { ...text, personalData: true, personalDataId: true } },
        [['1234 УБА', 'Toyota Prius', 2018, 'AA00000001'], ['5678 УНА', 'Hyundai Sonata', 2021, 'AA00000002']]
          .map(([Plate, Model, Year, Owner]) => ({ Plate, Model, Year, Owner }))],
    ]; // prettier-ignore
    for (const [code, name, classification, required, properties, records] of registries) {
      await api('POST', '/v1/databases', { code, name, classification, schema: { type: 'object', required, properties } });
      await api('POST', `/v1/databases/${code}/publish`, {});
      for (const content of records) await api('POST', `/data/${code}/latest/create`, { write: { content } });
    }
  },

  async workflow() {
    const api = at('workflow');
    const value = `<?xml version="1.0" encoding="UTF-8"?>
<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:nexus="https://github.com/gerege-systems/nexus-govstack/bpmn" targetNamespace="http://example.mn/permits">
  <process id="permit" name="Барилгын зөвшөөрөл" isExecutable="true">
    <startEvent id="asked" name="Хүсэлт"><extensionElements>
      <nexus:field name="address" title="Хаяг" type="text" required="true"/>
      <nexus:field name="area" title="Талбай (м²)" type="number" required="true"/>
    </extensionElements></startEvent>
    <sequenceFlow id="f1" sourceRef="asked" targetRef="look"/>
    <userTask id="look" name="Хүсэлтийг шалгах"><extensionElements>
      <nexus:task groups="clerks" due="P3D"/>
      <nexus:field name="good" title="Барьж болох уу?" type="yes-no" required="true"/>
    </extensionElements></userTask>
    <sequenceFlow id="f2" sourceRef="look" targetRef="which"/>
    <exclusiveGateway id="which" name="Болох уу?" default="f4"/>
    <sequenceFlow id="f3" sourceRef="which" targetRef="granted"><conditionExpression>good &amp;&amp; area &lt; 500</conditionExpression></sequenceFlow>
    <sequenceFlow id="f4" sourceRef="which" targetRef="refused"/>
    <endEvent id="granted" name="Зөвшөөрсөн"/>
    <endEvent id="refused" name="Татгалзсан"/>
  </process>
</definitions>`;
    await staff(api, [['saraa@example.mn', 'Д. Сараа', 'clerks']]);
    const { id } = await api('POST', '/processes', { name: 'Барилгын зөвшөөрөл', type: 'Public', processBody: [{ code: 'bpmn', value }] });
    for (const [address, area] of [['СБД, 1-р хороо', 120], ['ХУД, 11-р хороо', 80], ['БЗД, 5-р хороо', 900], ['БГД, 3-р хороо', 240]]) {
      await api('POST', `/processes/${id}/start`, { processStartedBy: 'bat@example.mn', values: { address, area } });
    } // prettier-ignore
    // Half are decided; the other two wait for whoever tries the page.
    const saraa = at('workflow', ['X-WorkflowBB-User', 'saraa@example.mn']);
    let open = [];
    for (let i = 0; i < 40 && open.length < 4; i++) {
      await wait(250);
      open = list(await saraa('GET', '/v1/tasks'));
    }
    for (const task of open.slice(0, 2)) await saraa('POST', `/v1/tasks/${task.id}/complete`, { values: { good: true } });
  },

  async registration() {
    const api = at('registration');
    const service = JSON.parse(readFileSync('apps/registration/web/example.json', 'utf8'));
    await api('POST', '/v1/services', service);
    await api('POST', `/v1/services/${service.key}/publish`);
    await staff(api, [
      ['saraa@example.mn', 'Д. Сараа', 'front-desk'],
      ['temuulen@example.mn', 'Т. Тэмүүлэн', 'inspectors'],
      ['oyunaa@example.mn', 'Г. Оюунаа', 'registrars'],
    ]);

    // Applicants sign in at the Identity block, and hear by the Messaging block.
    const { redirectUri, publicKey, settings } = await api('GET', '/v1/settings');
    const { errors } = await at('identity')('POST', '/client-mgmt/oidc-client', {
      requestTime: new Date().toISOString(),
      request: {
        clientId: 'registration', clientName: 'Төрийн үйлчилгээний портал', relyingPartyId: 'registration', logoUri: `${address('registration')}/logo.png`,
        redirectUris: [redirectUri], publicKey, userClaims: ['name', 'email'], authContextRefs: ['idbb:acr:static-code'],
        grantTypes: ['authorization_code'], clientAuthMethods: ['private_key_jwt'],
      },
    }); // prettier-ignore
    if (errors?.length) throw new Error(`Identity refused the portal: ${JSON.stringify(errors)}`);
    await api('PUT', '/v1/connections/messaging', {
      description: 'Messaging блок',
      url: address('messaging'),
      headers: { Authorization: `Bearer ${key('messaging')}` },
    });
    await api('PUT', '/v1/settings', {
      ...settings,
      signIn: { issuer: address('identity'), clientId: 'registration' },
      notify: { connection: 'messaging', channel: 'email' },
    });

    // One company with its certificate, one at the registrar, one new, one draft.
    const front = at('registration', ['X-RegistrationBB-User', 'saraa@example.mn']);
    const registrar = at('registration', ['X-RegistrationBB-User', 'oyunaa@example.mn']);
    const companies = ['Тэнгэр Софт ХХК', 'Хөх Нуур ХХК', 'Алтан Гадас ХХК', 'Шинэ Зам ХХК'];
    for (const [n, company_name] of companies.entries()) {
      const mine = at('registration', ['X-RegistrationBB-User', `sample-${n + 1}`]);
      const { application } = await mine('POST', '/v1/my/applications', { service: service.key });
      const path = `/v1/my/applications/${application.id}`;
      const owners = [{ name: 'Б. Бат', share: 60 }, { name: 'Д. Сараа', share: 40 }]; // prettier-ignore
      await mine('PATCH', path, {
        values: { activity: 'other', turnover: 12000000 + n * 1000000, company_name, email: `company${n + 1}@example.mn`, phone: '9911-2233', owners },
      });
      if (n === 3) continue;
      await mine('POST', `${path}/documents`, { document: 'charter', name: 'charter.pdf', type: 'application/pdf', content: pdf('Company charter') });
      await mine('POST', `${path}/send`, { confirmed: true });
      if (n === 2) continue;
      await decide(front, application.id, true);
      if (n === 0) await decide(registrar, application.id, false);
    }
  },
};

// The lists of the blocks come as an array or under one name.
const list = (answer) => (Array.isArray(answer) ? answer : (Object.values(answer).find(Array.isArray) ?? []));

async function decide(desk, application, cash) {
  for (let i = 0; i < 40; i++) {
    const task = list(await desk('GET', '/v1/work/tasks')).find((t) => JSON.stringify(t).includes(application));
    if (task) {
      const path = `/v1/work/tasks/${task.id}`;
      if (cash) await desk('POST', `${path}/cash`, { receipt: 'R-1' });
      else await desk('POST', `${path}/claim`);
      return desk('POST', `${path}/decision`, { decision: 'approved' });
    }
    await wait(250);
  }
  throw new Error(`nobody has a task for the application ${application}`);
}

// The platform: the blocks in the demo workspace, let in for everybody there.
const as = (res) => ({ Cookie: res.headers.getSetCookie().map((c) => c.split(';')[0]).join('; '), Origin: platform }); // prettier-ignore
let me = as((await send('POST', `${platform}/api/v1/auth/dev-login`, {}, { Origin: platform })).res);
// Moving gives a new cookie; being there already, none.
const moved = await send('POST', `${platform}/api/v1/auth/workspace`, { workspace_id: '00000000-0000-0000-0000-000000000001' }, me);
if (moved.body.switched !== false) me = as(moved.res);
for (const block of Object.keys(port)) {
  const { external } = JSON.parse(readFileSync(`${dev}/catalog/manifests/${block}.json`, 'utf8'));
  await send('POST', `${platform}/api/v1/workspace/apps/${block}/install`, {}, me);
  await send('PUT', `${platform}/api/v1/workspace/consents/${external.sso_client_id}`, { scopes: external.scopes }, me);
}

for (const block of Object.keys(port)) {
  const done = `${dev}/keys/${block}.seeded`;
  if (existsSync(done)) continue;
  await seeds[block]();
  writeFileSync(done, '');
  console.log(`  ${block}`);
}
