#!/usr/bin/env node
// Makes the service, the applications and the tasks that GovStack's tests take
// to be there, in a block on REGISTRATION with the key in CONFORMANCE_KEY. The
// tests have ids written in them, which the block chooses itself: so while each
// thing is made through the API, the database of DATABASE_URL is told by psql to
// give it that id. Only for a database that is thrown away afterwards.
import { spawnSync } from 'node:child_process';

const at = process.env.REGISTRATION ?? 'http://localhost:3334';

async function call(path, body) {
  const headers = { Authorization: `Bearer ${process.env.CONFORMANCE_KEY}`, 'Content-Type': 'application/json' };
  const res = await fetch(at + path, { method: 'POST', headers, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`${path} answered ${res.status}: ${await res.text()}`);
  return res.json();
}

function sql(text) {
  const { status, error } = spawnSync('psql', [process.env.DATABASE_URL, '-v', 'ON_ERROR_STOP=1', '-qc', text], { stdio: 'inherit' });
  if (status !== 0) throw error ?? new Error(`psql exited with ${status}`);
}

// withIds does something while what it makes in the tables gets these ids.
async function withIds(ids, make) {
  const each = (to) => sql(Object.entries(ids).map(([table, id]) => `ALTER TABLE ${table} ALTER id SET DEFAULT ${to(id)}`).join('; ')); // prettier-ignore
  each((id) => `'${id}'`);
  const made = await make();
  each(() => 'gen_random_uuid()');
  return made;
}

const key = 'p2c9280957e579ad7017e58a3399f0068';
const field = (id, label) => ({ id, type: 'text', label: { en: label } });
const service = {
  key,
  name: { en: 'Post partum registration service' },
  description: { en: 'Registers a mother and her child for care after birth' },
  type: 'Public',
  languages: ['en'],
  registrations: [{ id: 'mcts', name: { en: 'MCTS' }, mandatory: 'all' }],
  screens: [{ id: 'mother', kind: 'form', name: { en: 'Mother' }, elements: [field('name', 'Name')] }],
  roles: [
    {
      id: 'handler',
      name: { en: 'Handler' },
      kind: 'human',
      groups: ['handlers'],
      elements: [field('remark', 'Remark')],
      approved: { to: ['end'] },
      rejected: { to: ['end'] },
      sentBack: {},
    },
  ],
  start: ['handler'],
  messages: {},
};
await withIds({ services: 'f7d33db0-2809-484e-a780-76b7ccd4ecbf' }, () => call('/v1/services', service));
await call(`/v1/services/${key}/publish`);
sql(`UPDATE eforms SET id = 'd98a205a-679b-485b-823d-7a32a391e744' WHERE NOT is_role`);

const apply = (applicantId) => () => call(`/services/${key}/applications`, { applicationName: 'Post partum', applicantId });
await withIds({ applications: '81c4445c-bff6-11ed-afa1-0242ac120002', tasks: '81c4445c-bff6-11ed-afa1-0242ac120002' }, apply('somebody'));
await withIds({ applications: 'b8508d35-c2f3-442b-88a1-267ca25e85c0' }, apply('42962de0-bdb2-11ed-9397-0242ac120004'));
await withIds({ tasks: 'd1e33d56-c5c7-4272-aeb6-bc2732cce1f2' }, apply('somebody else'));
