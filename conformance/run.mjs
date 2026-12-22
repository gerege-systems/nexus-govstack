#!/usr/bin/env node
// Runs GovStack's own API tests for one building block against what answers on
// http://localhost:3333, the address written in those tests:
//
//   node conformance/run.mjs messaging
//   node conformance/run.mjs messaging --update  # after a scenario starts to pass
//
// Consent's tests speak only HTTPS and send no key. For those a small proxy
// stands in between, with a certificate made here and the key in CONFORMANCE_KEY.
// Identity's send a token that ran out in 2023: there the block listens on
// another port, and what stands on 3333 puts the key in its place. So do
// Registries and Registration, whose tests send no key either. Workflow's call
// https://localhost, so what stands in front of it has the certificate, on port
// 443.
//
// The tests are GovStack's, at the commit in blocks.json, and are not changed
// here. blocks.json lists the scenarios that pass. One that stops passing fails
// the run, and so does one that starts to and is not listed: the list is the
// evidence docs/GOVSTACK.md points to, so it has to be true both ways.
import { spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import { appendFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const listFile = join(dirname(fileURLToPath(import.meta.url)), 'blocks.json');
const blocks = JSON.parse(readFileSync(listFile, 'utf8'));
const [name, ...flags] = process.argv.slice(2);
const block = blocks[name];
if (!block) {
  console.error(`usage: node conformance/run.mjs ${Object.keys(blocks).join('|')} [--update]`);
  process.exit(2);
}

function must(command, args, cwd) {
  const { status, error } = spawnSync(command, args, { cwd, stdio: 'inherit' });
  if (status !== 0) throw error ?? new Error(`${command} ${args.join(' ')} exited with ${status}`);
}

// The two tools GovStack's tests are written for. Each installs what the tests
// need, says how to run them, and names a scenario by its place in its file.
const runners = {
  cucumber: {
    install: (tests) => must('yarn', ['install', '--frozen-lockfile', '--ignore-scripts', '--ignore-engines', '--silent'], tests),
    command: (tests, report) => [join(tests, 'node_modules/.bin/cucumber-js'), ['--format', `json:${report}`]],
    place: (feature, e) => `${feature.uri}:${e.line}`,
    why: (message) => message?.split('\n')[0],
  },
  behave: {
    install: (tests) => {
      must('python3', ['-m', 'venv', 'venv'], tests);
      must('venv/bin/pip', ['install', '-q', '--disable-pip-version-check', '-r', 'requirements.txt'], tests);
    },
    command: (tests, report) => [join(tests, 'venv/bin/behave'), ['--format', 'json', '--outfile', report]],
    place: (_, e) => e.location,
    why: (message) => [message ?? ''].flat().join('\n').trim().split('\n').at(-1), // a traceback
  },
};
const runner = runners[block.runner ?? 'cucumber'];

// onward passes a request to the block, with the key where one is wanted.
const onward =
  (port, keyed = '/') =>
  (req, res) => {
    const headers = { ...req.headers, ...(req.url.startsWith(keyed) && { authorization: `Bearer ${process.env.CONFORMANCE_KEY}` }) };
    const request = http.request({ host: 'localhost', port, method: req.method, path: req.url, headers }, (answer) => {
      res.writeHead(answer.statusCode, answer.headers);
      answer.pipe(res);
    });
    request.on('error', () => res.writeHead(502).end());
    req.pipe(request);
  };

// The certificate is for this run only.
function certificate(directory) {
  const [key, cert] = [join(directory, 'proxy.key'), join(directory, 'proxy.crt')];
  const subject = '-days 1 -subj /CN=localhost -addext subjectAltName=DNS:localhost';
  must(
    'openssl',
    [...`req -x509 -batch -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes ${subject}`.split(' '), '-keyout', key, '-out', cert],
    directory,
  );
  return { key: readFileSync(key), cert: readFileSync(cert) };
}

// The tests are told to trust the proxy's certificate.
async function proxy(directory) {
  const server = https.createServer(certificate(directory), onward(3333));
  await once(server.listen(0, '127.0.0.1'), 'listening');
  return server;
}

// In front of a block on another port, for tests that have the address written
// in them and a key that nobody has.
async function gateway({ port, keyed, secure }, directory) {
  const server = secure ? https.createServer(certificate(directory), onward(port, keyed)) : http.createServer(onward(port, keyed));
  await once(server.listen(secure ?? 3333), 'listening');
  return server;
}

// One checkout for each commit, so that a changed pin never runs old tests.
const checkout = join(process.env.CONFORMANCE_CACHE ?? join(tmpdir(), 'govstack-tests'), `${name}-${block.commit}`);
const tests = join(checkout, block.tests);
if (!existsSync(join(checkout, 'ready'))) {
  mkdirSync(checkout, { recursive: true });
  must('git', ['init', '-q'], checkout);
  must('git', ['fetch', '-q', '--depth', '1', block.repository, block.commit], checkout);
  must('git', ['checkout', '-q', '--force', 'FETCH_HEAD'], checkout);
  runner.install(tests);
  writeFileSync(join(checkout, 'ready'), '');
}

const report = join(checkout, 'report.json');
writeFileSync(report, '');
// It exits with 1 when a scenario fails, which is judged below. What it prints is
// every request and answer; only a run that never got that far is worth reading.
const server = block.proxy ? await proxy(checkout) : block.gateway ? await gateway(block.gateway, checkout) : undefined;
const env = { ...process.env, ...(block.proxy && { REQUESTS_CA_BUNDLE: join(checkout, 'proxy.crt') }) };
for (const [variable, value] of Object.entries(block.proxy ?? {})) {
  env[variable] = value.replace('{address}', `localhost:${server.address().port}`);
}
const run = spawn(...runner.command(tests, report), { cwd: tests, env, stdio: ['ignore', 'ignore', 'pipe'] });
let stderr = '';
run.stderr.setEncoding('utf8').on('data', (text) => (stderr = (stderr + text).slice(-4000)));
await once(run, 'close');
server?.close();
server?.closeAllConnections();
const raw = readFileSync(report, 'utf8');
if (!raw) {
  console.error(stderr);
  throw new Error('the tests did not run');
}

const seen = {};
const results = JSON.parse(raw).flatMap((feature) =>
  (feature.elements ?? [])
    .filter((e) => e.type === 'scenario')
    .map((e) => {
      // The rows of an outline share a line and a name: number them.
      const place = runner.place(feature, e).replace(/^features\//, '');
      const row = (seen[place] = (seen[place] ?? 0) + 1);
      return {
        id: `${place}#${row} ${e.name}`,
        passed: e.steps.every((s) => s.result?.status === 'passed'),
        why: runner.why(e.steps.find((s) => s.result?.status !== 'passed')?.result?.error_message) ?? '',
      };
    }),
);
if (results.length === 0) throw new Error('no scenario ran');
const passed = results
  .filter((r) => r.passed)
  .map((r) => r.id)
  .sort();

if (flags.includes('--update')) {
  block.passing = passed;
  writeFileSync(listFile, `${JSON.stringify(blocks, null, 2)}\n`);
}
const lost = block.passing.filter((id) => !passed.includes(id));
const unlisted = passed.filter((id) => !block.passing.includes(id));

for (const r of results) console.log(`${r.passed ? 'pass' : 'FAIL'}  ${r.id}${r.why ? `\n        ${r.why}` : ''}`);
const summary = `GovStack ${name}: ${passed.length} of ${results.length} scenarios pass`;
console.log(`\n${summary}`);
if (process.env.GITHUB_STEP_SUMMARY) {
  const rows = results.map((r) => `| ${r.passed ? '✅' : '❌'} | ${r.id.replaceAll('|', '\\|')} |`);
  appendFileSync(process.env.GITHUB_STEP_SUMMARY, `### ${summary}\n\n| | Scenario |\n| --- | --- |\n${rows.join('\n')}\n\n`);
}
for (const id of lost) console.error(`no longer passes: ${id}`);
for (const id of unlisted) console.error(`passes and is not listed (run with --update): ${id}`);
process.exit(lost.length || unlisted.length ? 1 : 0);
