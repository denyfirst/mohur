// Saving a file that came through Mohur: it is marked as a download, whole
// before it has its name, and a failure leaves nothing behind (S39, C98).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { MARK, saveFile } from '../src/core/saving.mjs';

const fail = (code) => Object.assign(new Error(`${code}: C:\\Users\\Aylin`), { code });

function folder(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-saving-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  return dir;
}

test('a saved file is marked before it holds anything, and whole before it has its name', async (t) => {
  const dir = folder(t);
  const file = path.join(dir, 'Invoice.docm');
  const seen = [];
  const marked = await saveFile(file, Buffer.from('macros'), {
    mark: async (f) => { seen.push(['mark', path.dirname(f) === dir, fs.statSync(f).size, fs.existsSync(file)]); return true; },
    move: async (from, to) => { seen.push(['move', fs.readFileSync(from, 'utf8'), to === file, fs.existsSync(file)]); fs.renameSync(from, to); },
  });
  assert.equal(marked, true);
  assert.deepEqual(seen, [['mark', true, 0, false], ['move', 'macros', true, false]]);
  assert.deepEqual(fs.readdirSync(dir), ['Invoice.docm']);
  assert.equal(fs.readFileSync(file, 'utf8'), 'macros');

  // A drive that takes no mark gets the file all the same, and it is said.
  assert.equal(await saveFile(file, Buffer.from('again'), { mark: async () => false }), false);
  assert.equal(fs.readFileSync(file, 'utf8'), 'again');
  assert.deepEqual(fs.readdirSync(dir), ['Invoice.docm']);
});

test('the mark says only that the file came from the internet', () => {
  assert.equal(MARK, '[ZoneTransfer]\r\nZoneId=3\r\n');
});

test('Windows reads the mark, also on a file saved over one without', { skip: process.platform !== 'win32' }, async (t) => {
  const dir = folder(t);
  for (const name of ['new.js', 'Hesabat ə.pdf', 'x'.repeat(250) + '.pdf']) {
    const file = path.join(dir, name);
    if (name === 'new.js') fs.writeFileSync(file, 'one without a mark');
    assert.equal(await saveFile(file, Buffer.from('bytes')), true, name);
    assert.equal(fs.readFileSync(path.toNamespacedPath(file) + ':Zone.Identifier', 'latin1'), MARK);
    assert.equal(fs.readFileSync(file, 'utf8'), 'bytes');
  }
  assert.equal(fs.readdirSync(dir).length, 3);
});

test('a file that cannot be saved leaves nothing behind, keeps the one that was there, and says why in plain words', async (t) => {
  const dir = folder(t);
  const file = path.join(dir, 'plan.pdf');
  fs.writeFileSync(file, 'the old one');
  const cases = [['ENOSPC', /not enough room/], ['EBUSY', /open in another program/], ['EPERM', /may not take new files/], ['EACCES', /may not take/], ['EROFS', /may not take/], ['EIO', /Choose another folder/]];
  for (const [code, says] of cases) {
    await assert.rejects(saveFile(file, Buffer.from('new'), { move: async () => { throw fail(code); } }), (e) => says.test(e.message) && !e.message.includes('Aylin'), code);
    assert.deepEqual(fs.readdirSync(dir), ['plan.pdf']);
    assert.equal(fs.readFileSync(file, 'utf8'), 'the old one');
  }
  // The write itself fails: the data is no data.
  await assert.rejects(saveFile(file, { not: 'bytes' }), /could not be saved/);
  await assert.rejects(saveFile(path.join(dir, 'gone', 'plan.pdf'), Buffer.from('new')), /Choose another folder/);
  assert.deepEqual(fs.readdirSync(dir), ['plan.pdf']);
});
