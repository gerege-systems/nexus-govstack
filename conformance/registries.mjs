#!/usr/bin/env node
// Makes the registries that GovStack's tests take to be there, in a block on
// REGISTRIES with the key in CONFORMANCE_KEY. The people are made up. Some
// numbers that the block gives itself are written in the tests: those are set in
// its database, DATABASE_URL, so this is only for one of tests.
import { execFileSync } from 'node:child_process';

const at = process.env.REGISTRIES ?? 'http://localhost:3334';

async function call(method, path, body) {
  const headers = { Authorization: `Bearer ${process.env.CONFORMANCE_KEY}`, 'Content-Type': 'application/json' };
  const res = await fetch(at + path, { method, headers, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`${method} ${path} answered ${res.status}: ${await res.text()}`);
}

const psql = (sql) => execFileSync('psql', [process.env.DATABASE_URL, '-v', 'ON_ERROR_STOP=1', '-qc', sql]);
const numberNext = (id) => psql(`ALTER TABLE databases ALTER COLUMN id RESTART WITH ${id}`);

const text = { type: 'string' };
const schema = {
  type: 'object',
  properties: { ID: { ...text, personalDataId: true }, FirstName: text, LastName: text, BirthCertificateID: text },
};
// The ones that are read and deleted by their numbers.
for (const id of [1, 123, 8438778473, 3287483474, 8484848484, 75858, 6745, 896756, 234234]) {
  numberNext(id);
  await call('POST', '/v1/databases', { code: `number${id}`, name: `Number ${id}`, schema });
}
numberNext(1000);
for (const code of ['registryname', 'registryempty', 'MCTS']) {
  await call('POST', '/v1/databases', { code, name: code, schema });
  await call('POST', `/v1/databases/${code}/publish`, { version: '111' });
}
const people = `
  EE378627348834|Dina|Hill|RR-1
  EE378627348855|Dina|Dale|RR-2
  RR378627348834|Dina|Rivers|RR-3
  DD378627348834|Dina|Woods|RR-4
  EE123627348834|John|Bon|RR-3334537999
  EE1000000001|John Helmut|Stone|RR-5
  EE1000000002|Eva|Lake|RR-6
  EE1000000003|Maria|Smith|EE6546273487865
  EE378129127223|Billy|Johnson|RR-1112223331
  EE1112223331|Billy|Johnson|RR-1112223331
  EE3784545277266|Philip|Red|RR-30045370099
  EE34462734834865|Alex|Green|RR-441124937
  EE61287673487865|Alise|Black|RR-49075937
  EE6534523487865|Zyra|Blue|RR-24523937
  EE1000000004|Alina|Field|RR-7
  EE1000000005|Casandra|Field|RR-8
  EE1000000006|Olga|Field|RR-9
  EE1000000007|Kept|Record|RR-10`;
const write = people
  .trim()
  .split('\n')
  .map((line) => line.trim().split('|'))
  .map(([ID, FirstName, LastName, BirthCertificateID]) => ({ content: { ID, FirstName, LastName, BirthCertificateID } }));
await call('POST', '/data/registryname/111/createEntries', { write });

const read = '80bcb084-fa17-11ed-be56-0242ac120002';
psql(`BEGIN;
  SET LOCAL session_replication_role = replica; -- the record and what refers to it change one after the other
  UPDATE uniques SET record_id = '${read}' WHERE record_id = (SELECT id FROM records WHERE data::text LIKE '%EE1000000007%');
  UPDATE records SET id = '${read}' WHERE data::text LIKE '%EE1000000007%';
  COMMIT`);
