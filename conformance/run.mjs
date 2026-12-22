#!/usr/bin/env node
// Runs GovStack's own API tests for one building block against what answers on
// http://localhost:3333, the address written in those tests:
//
//   node conformance/run.mjs identity
//   node conformance/run.mjs identity --update   # after a scenario starts to pass
//
// The tests are GovStack's, at the commit in blocks.json, and are not changed
// here. blocks.json lists the scenarios that pass. One that stops passing fails
// the run, and so does one that starts to and is not listed: the list is the
// evidence docs/GOVSTACK.md points to, so it has to be true both ways.
import { spawnSync } from 'node:child_process';
import { appendFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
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

// One checkout for each commit, so that a changed pin never runs old tests.
const checkout = join(process.env.CONFORMANCE_CACHE ?? join(tmpdir(), 'govstack-tests'), `${name}-${block.commit}`);
const tests = join(checkout, block.tests);
if (!existsSync(join(checkout, 'ready'))) {
  mkdirSync(checkout, { recursive: true });
  must('git', ['init', '-q'], checkout);
  must('git', ['fetch', '-q', '--depth', '1', block.repository, block.commit], checkout);
  must('git', ['checkout', '-q', '--force', 'FETCH_HEAD'], checkout);
  must('yarn', ['install', '--frozen-lockfile', '--ignore-scripts', '--ignore-engines', '--silent'], tests);
  writeFileSync(join(checkout, 'ready'), '');
}

const report = join(checkout, 'report.json');
writeFileSync(report, '');
// It exits with 1 when a scenario fails, which is judged below. What it prints is
// every request and answer; only a run that never got that far is worth reading.
const run = spawnSync(join(tests, 'node_modules/.bin/cucumber-js'), ['--format', `json:${report}`], { cwd: tests, encoding: 'utf8', maxBuffer: 1 << 28 });
const raw = readFileSync(report, 'utf8');
if (!raw) {
  console.error(run.stderr.slice(-4000));
  throw run.error ?? new Error('the tests did not run');
}

const seen = {};
const results = JSON.parse(raw).flatMap((feature) =>
  feature.elements
    .filter((e) => e.type === 'scenario')
    .map((e) => {
      // The rows of an outline share a line and a name: number them.
      const place = `${feature.uri.replace(/^features\//, '')}:${e.line}`;
      const row = (seen[place] = (seen[place] ?? 0) + 1);
      return {
        id: `${place}#${row} ${e.name}`,
        passed: e.steps.every((s) => s.result.status === 'passed'),
        why: e.steps.find((s) => s.result.status !== 'passed')?.result.error_message?.split('\n')[0] ?? '',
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
