#!/usr/bin/env node
// Writes a catalogue of the building blocks at the addresses they have on this
// machine: node dev/catalog.mjs DIRECTORY identity:8090 messaging:8091 …
import { readFileSync, writeFileSync } from 'node:fs';

const [directory, ...blocks] = process.argv.slice(2);
const apps = blocks.map((entry) => {
  const [slug, port] = entry.split(':');
  const text = readFileSync(`apps/${slug}/manifest.json`, 'utf8').replaceAll(`https://${slug}.example.mn`, `http://127.0.0.1:${port}`);
  writeFileSync(`${directory}/manifests/${slug}.json`, text);
  const { id, name, version, menus } = JSON.parse(text);
  const translations = { mn: { name: menus[0].labels.mn } };
  return { id, slug, name, description: `GovStack ${name}`, category: 'GovStack', visibility: 'public', version, translations };
});
writeFileSync(`${directory}/apps.json`, JSON.stringify(apps, null, 2));
