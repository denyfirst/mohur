// The app's packages: those that are installed are those the lock file names,
// and each that ships has its licence in docs/third-party.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { PACKAGES } from '../../packaging/windows/check-package.mjs';

const client = path.resolve(import.meta.dirname, '..');
const read = (...at) => fs.readFileSync(path.join(client, ...at), 'utf8').replaceAll('\r\n', '\n');
const json = (...at) => JSON.parse(read(...at));

test('what is installed is what the lock file names: if not, run npm ci --ignore-scripts in client', () => {
  const wanted = json('package-lock.json').packages, installed = json('node_modules', '.package-lock.json').packages;
  for (const [at, p] of Object.entries(installed)) {
    assert.equal(p.version, wanted[at]?.version, `${at} is not the version the lock file names`);
    assert.equal(p.integrity, wanted[at].integrity, `${at} is not the package the lock file names`);
    assert.equal(json(at, 'package.json').version, p.version, `${at} holds another version`);
  }
  for (const [at, p] of Object.entries(wanted)) assert.ok(at === '' || p.optional || installed[at], `${at} is not installed`);
});

test('every package that ships has its licence in docs/third-party, as it came (C149)', () => {
  const rows = read('..', 'docs', 'third-party', 'README.md').split('\n').filter((line) => /^\| .* \|$/.test(line)).slice(1)
    .map((line) => line.slice(2, -2).split(' | '));
  const app = rows.filter(([, where]) => where.includes('the app'));
  const names = app.map(([what]) => /^`([^`]+)`/.exec(what)?.[1] ?? what);
  assert.deepEqual(names, ['Schibsted Grotesk, a typeface', ...PACKAGES, 'electron']);
  for (const [i, name] of names.entries()) {
    if (i === 0) continue;
    // From the lock file: the library for Windows is installed only there.
    const { license, version } = json('package-lock.json').packages[`node_modules/${name}`];
    const [what, , licence, text] = app[i];
    assert.equal(licence, license, name);
    const own = path.join('node_modules', name, 'LICENSE');
    if (fs.existsSync(path.join(client, own))) {
      const [, file] = /^`([^`]+)`/.exec(text);
      assert.equal(read('..', 'docs', 'third-party', file), read(own), `${file} is not the licence that came with ${name}`);
    } else {
      // libsignal's packages hold no text. Theirs is the one Mohur is under.
      assert.equal(license, 'AGPL-3.0-only', name);
      assert.match(read('..', 'LICENSE'), /^ +GNU AFFERO GENERAL PUBLIC LICENSE\n +Version 3, 19 November 2007\n/);
    }
    const source = /https:\/\/\S+\/tree\/v(\S+)$/.exec(what);
    if (name === '@signalapp/libsignal-client') assert.equal(source?.[1], version, 'the source named is of another version');
  }
});
