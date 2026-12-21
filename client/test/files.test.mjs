// Files, without servers: names as shown and saved, a picked file waiting
// for Send, the kind drawn for a name, and the copies the sender's app keeps.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { Engine } from '../src/core/engine.mjs';
import { cleanFileName, HIDDEN_RANGES, MAX_NAME } from '../src/core/files.mjs';
import { Picked } from '../src/core/picked.mjs';
import { b64 } from '../src/core/proto.mjs';
import { fileKind } from '../src/renderer/filetypes.mjs';

const here = path.dirname(fileURLToPath(import.meta.url));
const ch = (cp) => String.fromCodePoint(cp);

test('a file name is shown and saved only as plain visible characters', () => {
  const cases = [
    ['contract.pdf', 'contract.pdf'],
    ['Müqavilə 2026.pdf', 'Müqavilə 2026.pdf'],
    // Right-to-left override: "invoice[RLO]fdp.exe" reads as "invoiceexe.pdf".
    ['invoice' + ch(0x202e) + 'fdp.exe', 'invoicefdp.exe'],
    ['a' + ch(0x200b) + 'b' + ch(0x2066) + 'c' + ch(0xfeff) + '.txt', 'abc.txt'],
    ['line\nbreak\r\ttab' + ch(0) + '.txt', 'linebreaktab.txt'],
    ['a:b' + ch(0x5c) + 'c/d|e?f*g<h>"i.txt', 'a_b_c_d_e_f_g_h__i.txt'],
    ['../../evil.txt', '.._.._evil.txt'],
    ['CON', '_CON'],
    ['con.txt', '_con.txt'],
    ['LPT9.log', '_LPT9.log'],
    ['com' + ch(0xb9) + '.txt', '_com' + ch(0xb9) + '.txt'],
    ['console.txt', 'console.txt'],
    ['report. .', 'report'],
    ['notes.txt...', 'notes.txt'],
    ['  padded.txt  ', 'padded.txt'],
    ['...', 'file'],
    ['', 'file'],
    [ch(0x202e) + ch(0x200b), 'file'],
    [null, 'file'],
  ];
  for (const [given, want] of cases) assert.equal(cleanFileName(given), want, JSON.stringify(given));

  // A long name keeps its extension and fits Windows.
  const long = cleanFileName('a'.repeat(300) + '.txt');
  assert.equal(Array.from(long).length, MAX_NAME);
  assert.ok(long.endsWith('a.txt'));
  const wide = cleanFileName('ə'.repeat(300) + '.pdf');
  assert.equal(Array.from(wide).length, MAX_NAME);
  assert.ok(wide.endsWith('.pdf'));
  // An "extension" too long to be one is cut like the rest.
  assert.equal(Array.from(cleanFileName('x.' + 'y'.repeat(400))).length, MAX_NAME);

  // No hidden character survives, from anywhere in the ranges.
  for (const [a, b] of HIDDEN_RANGES) {
    for (const cp of new Set([a, b, Math.floor((a + b) / 2)])) assert.equal(cleanFileName('x' + ch(cp) + 'y.txt'), 'xy.txt', cp.toString(16));
  }
});

test('the app ships no hidden or direction characters in its code', () => {
  const hiddenIn = (text) => [...text].some((c) => HIDDEN_RANGES.some(([a, b]) => c.codePointAt(0) >= a && c.codePointAt(0) <= b && c !== '\n' && c !== '\r' && c !== '\t'));
  const walk = (dir) => fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? walk(path.join(dir, e.name)) : [path.join(dir, e.name)]));
  const files = walk(path.join(here, '..', 'src')).filter((f) => /\.(mjs|cjs|js|html|css)$/.test(f));
  assert.ok(files.length > 5);
  for (const f of files) assert.equal(hiddenIn(fs.readFileSync(f, 'utf8')), false, f);
});

test('a picked file goes once, only with its token and only to whom it was picked for', () => {
  const p = new Picked();
  const data = Buffer.from('hello');
  const held = p.hold('kamran@beta.example', 'hello.txt', data);
  assert.deepEqual(Object.keys(held).sort(), ['name', 'size', 'token']);
  assert.equal(held.size, 5);
  assert.ok(held.token.length >= 24);
  const got = p.take('kamran@beta.example', held.token);
  assert.equal(got.name, 'hello.txt');
  assert.ok(got.data.equals(data));
  // Once taken, it is gone.
  assert.throws(() => p.take('kamran@beta.example', held.token), /no longer waiting/);

  // A wrong token, a wrong person, or anything odd drops it.
  const tries = [
    (t) => ['kamran@beta.example', t.slice(0, -1) + (t.endsWith('A') ? 'B' : 'A')],
    (t) => ['murad@alpha.example', t],
    (t) => ['kamran@beta.example', t + 'x'],
    () => ['kamran@beta.example', ''],
    () => ['kamran@beta.example', undefined],
    (t) => [undefined, t],
    (t) => ['kamran@beta.example', { toString: () => t }],
  ];
  for (const bad of tries) {
    const h = p.hold('kamran@beta.example', 'x.txt', data);
    assert.throws(() => p.take(...bad(h.token)), /no longer waiting/);
    assert.equal(p.waiting, false);
    assert.throws(() => p.take('kamran@beta.example', h.token), /no longer waiting/);
  }

  // A newer pick replaces the one before.
  const first = p.hold('kamran@beta.example', 'a.txt', data);
  const second = p.hold('kamran@beta.example', 'b.txt', data);
  assert.notEqual(first.token, second.token);
  assert.throws(() => p.take('kamran@beta.example', first.token), /no longer waiting/);

  // Cancel drops only with the right token.
  const c = p.hold('kamran@beta.example', 'c.txt', data);
  p.cancel('wrong');
  p.cancel(undefined);
  assert.equal(p.waiting, true);
  p.cancel(c.token);
  assert.equal(p.waiting, false);
  // The page that showed it ended.
  const d = p.hold('a@b.c', 'x.txt', Buffer.from('x'));
  p.drop();
  assert.equal(p.waiting, false);
  assert.throws(() => p.take('a@b.c', d.token), /no longer waiting/);
  assert.throws(() => p.take('kamran@beta.example', c.token), /no longer waiting/);

  // Only a name and bytes are held.
  for (const args of [['k@b.example', 'a', 'text'], ['k@b.example', null, data], [null, 'a', data], ['k@b.example', 'a', new Uint8Array(3)]]) {
    assert.throws(() => p.hold(...args), /refused/);
  }
  assert.equal(p.waiting, false);
});

test("a file's kind comes from its name alone", () => {
  const cases = [
    ['contract.pdf', 'pdf', 'PDF'], ['REPORT.PDF', 'pdf', 'PDF'], ['plan.adoc', 'text', 'ADOC'], ['notes.txt', 'text', 'TXT'],
    ['source.zip', 'archive', 'ZIP'], ['backup.tar.gz', 'archive', 'GZ'], ['engine.mjs', 'code', 'MJS'], ['Dockerfile', 'code', 'DOCK'],
    ['table.xlsx', 'sheet', 'XLSX'], ['deck.pptx', 'slides', 'PPTX'], ['letter.docx', 'doc', 'DOCX'], ['photo.jpeg', 'image', 'JPG'],
    ['song.flac', 'audio', 'FLAC'], ['clip.mp4', 'video', 'MP4'], ['setup.exe', 'program', 'EXE'], ['run.ps1', 'code', 'PS1'],
    ['tool.msixbundle', 'program', 'MSIX'], ['id.pem', 'key', 'PEM'], ['font.woff2', 'font', 'WOFF'], ['disk.iso', 'disk', 'ISO'],
    ['readme', 'other', 'FILE'], ['.env', 'other', 'FILE'], ['file.', 'other', 'FILE'], ['odd.weird', 'other', 'WEIR'],
    ['x.' + 'a'.repeat(13), 'other', 'FILE'], ['x.pd f', 'other', 'FILE'], ['x.' + ch(0x202e) + 'fdp', 'other', 'FILE'], ['x.ə', 'other', 'FILE'],
    ['', 'other', 'FILE'], [null, 'other', 'FILE'],
  ];
  for (const [name, kind, label] of cases) assert.deepEqual(fileKind(name), { kind, label }, String(name));
  // A label is at most four letters or digits, whatever the name.
  for (const name of ['a.abcdefghijkl', 'a.b1', 'a.<svg>', 'a.' + '9'.repeat(12)]) assert.match(fileKind(name).label, /^[A-Z0-9]{1,4}$/);
});

// An engine over a vault in a folder of its own, with no network.
function offlineEngine(data) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-files-'));
  const offline = { request: async () => { throw new Error('offline'); }, txt: async () => { throw new Error('offline'); } };
  const app = new Engine({ data, file: path.join(dir, 'vault.bin'), save: async () => {} }, offline, { appVersion: '0.1.4' });
  return { app, dir, sent: path.join(dir, 'sent') };
}

// seal makes a file as the app sends it: AES-256-GCM, then its hash.
function seal(data) {
  const key = crypto.randomBytes(32);
  const iv = crypto.randomBytes(12);
  const c = crypto.createCipheriv('aes-256-gcm', key, iv);
  c.setAAD(Buffer.from('mohur/file/v1'));
  const sealed = Buffer.concat([c.update(data), c.final(), c.getAuthTag()]);
  return { sealed, file: { blob: 'B'.repeat(22), name: 'x', type: 'application/octet-stream', size: data.length, key: b64(key), iv: b64(iv), sha256: b64(crypto.createHash('sha256').update(sealed).digest()) } };
}

const me = { address: 'aylin@alpha.example', name: 'Aylin', domain: 'alpha.example', server: 'mohur.alpha.example', orgName: 'Alpha LLC', device: 1 };
const id = (c) => c.repeat(22);

test('a sent file opens again from its kept copy, checked, until its message or its 30 days are gone', async () => {
  const day = 24 * 60 * 60 * 1000;
  const now = Date.now();
  const fresh = seal(Buffer.from('a contract, kept'));
  const old = seal(Buffer.from('a month old'));
  const empty = seal(Buffer.alloc(0));
  const data = {
    v: 1, retention: 0, orgs: {}, pins: {}, people: [], read: {}, notices: [], outbox: [], me,
    convs: {
      'kamran@beta.example': [
        { id: id('a'), dir: 'out', kind: 'file', file: { ...fresh.file, name: 'contract' + ch(0x202e) + 'fdp.exe', local: true }, at: now - day, status: 'delivered' },
        { id: id('b'), dir: 'out', kind: 'file', file: { ...old.file, local: true }, at: now - 31 * day, status: 'delivered' },
        { id: id('c'), dir: 'out', kind: 'file', file: { ...fresh.file }, at: now - day, status: 'delivered' },
        { id: id('d'), dir: 'out', kind: 'file', file: { ...empty.file, name: 'empty.txt', local: true }, at: now - day, status: 'delivered' },
        { id: id('e'), dir: 'in', kind: 'file', file: { ...fresh.file }, at: now - 40 * day, received: now - day },
        { id: id('f'), dir: 'in', kind: 'file', file: { ...fresh.file }, at: now - day, received: now - 31 * day },
        // Ids that are not ids name no file.
        { id: '../vault.bin', dir: 'out', kind: 'file', file: { ...fresh.file, local: true }, at: now - day, status: 'delivered' },
        { id: 'x', dir: 'out', kind: 'file', file: { ...fresh.file, local: true }, at: now - day, status: 'delivered' },
      ],
    },
  };
  const { app, dir, sent } = offlineEngine(data);
  fs.mkdirSync(path.join(sent, 'stray-folder'), { recursive: true });
  fs.writeFileSync(path.join(sent, id('a')), fresh.sealed);
  fs.writeFileSync(path.join(sent, id('b')), old.sealed);
  fs.writeFileSync(path.join(sent, id('c')), fresh.sealed);
  fs.writeFileSync(path.join(sent, id('d')), empty.sealed);
  fs.writeFileSync(path.join(sent, id('z')), fresh.sealed);
  fs.writeFileSync(path.join(sent, id('a') + '.0123456789ab.tmp'), 'half written');
  fs.writeFileSync(path.join(sent, 'stray-folder', 'inside'), 'x');
  fs.writeFileSync(path.join(dir, 'vault.bin'), 'the vault');

  // What the window sees: names cleaned, and which files can be saved.
  const shown = app.snapshot().convs['kamran@beta.example'];
  assert.deepEqual(shown.map((m) => m.file.saveable), [true, false, false, true, true, false, true, true]);
  assert.equal(shown[0].file.name, 'contractfdp.exe');
  assert.equal(Object.hasOwn(shown[0].file, 'local'), false);

  const opened = await app.openFile('kamran@beta.example', id('a'));
  assert.equal(opened.data.toString(), 'a contract, kept');
  assert.equal(opened.name, 'contractfdp.exe');
  assert.equal((await app.openFile('kamran@beta.example', id('d'))).data.length, 0);
  await assert.rejects(app.openFile('kamran@beta.example', id('b')), /no longer available/);
  await assert.rejects(app.openFile('kamran@beta.example', id('c')), /no longer available/);
  await assert.rejects(app.openFile('kamran@beta.example', id('f')), /no longer available/);
  await assert.rejects(app.openFile('kamran@beta.example', '../vault.bin'), /no longer available/);
  await assert.rejects(app.openFile('kamran@beta.example', 'x'), /no longer available/);
  await assert.rejects(app.openFile('kamran@beta.example', id('q')), /not in this conversation/);

  // A copy changed on disk is refused.
  const copy = path.join(sent, id('a'));
  const flipped = Buffer.from(fresh.sealed);
  flipped[3] ^= 1;
  fs.writeFileSync(copy, flipped);
  await assert.rejects(app.openFile('kamran@beta.example', id('a')), /copy of this file was changed/);
  fs.writeFileSync(copy, old.sealed);
  await assert.rejects(app.openFile('kamran@beta.example', id('a')), /copy of this file was changed/);
  fs.writeFileSync(copy, Buffer.alloc(0));
  await assert.rejects(app.openFile('kamran@beta.example', id('a')), /copy of this file was changed/);
  fs.writeFileSync(copy, fresh.sealed);

  // The app tidies when it starts: only copies of saveable sent files stay.
  await app.start();
  await app.stop();
  assert.deepEqual(fs.readdirSync(sent).sort(), [id('a'), id('d')].sort());
  assert.equal(fs.readFileSync(path.join(dir, 'vault.bin'), 'utf8'), 'the vault', 'something outside the folder was touched');
  assert.equal((await app.openFile('kamran@beta.example', id('a'))).data.toString(), 'a contract, kept');
  // A copy deleted from under the app is said to be gone.
  fs.rmSync(path.join(sent, id('d')));
  await assert.rejects(app.openFile('kamran@beta.example', id('d')), /no longer available/);
});

test("a copy goes with its message when the organization's time runs out", async () => {
  const day = 24 * 60 * 60 * 1000;
  const now = Date.now();
  const f = seal(Buffer.from('x'));
  const data = {
    v: 1, retention: 7, orgs: {}, pins: {}, people: [], read: {}, notices: [], outbox: [], me,
    removed: { text: 'Alpha LLC removed you from Mohur on 1 December 2026. This app can no longer send or receive messages. Your conversations stay on this computer.', at: now - day },
    convs: {
      'kamran@beta.example': [
        { id: id('a'), dir: 'out', kind: 'file', file: { ...f.file, local: true }, at: now - 8 * day, status: 'delivered' },
        { id: id('b'), dir: 'out', kind: 'file', file: { ...f.file, local: true }, at: now - 2 * day, status: 'delivered' },
      ],
    },
  };
  const { app, sent } = offlineEngine(data);
  fs.mkdirSync(sent, { recursive: true });
  fs.writeFileSync(path.join(sent, id('a')), f.sealed);
  fs.writeFileSync(path.join(sent, id('b')), f.sealed);
  // Even a removed app deletes what its organization no longer keeps.
  await app.start();
  await app.stop();
  assert.deepEqual(data.convs['kamran@beta.example'].map((m) => m.id), [id('b')]);
  assert.deepEqual(fs.readdirSync(sent), [id('b')]);
});

test('an app with no folder of its own keeps no copies and touches no files', async () => {
  const f = seal(Buffer.from('x'));
  const data = {
    v: 1, retention: 0, orgs: {}, pins: {}, people: [], read: {}, notices: [], outbox: [], me,
    convs: { 'kamran@beta.example': [{ id: id('a'), dir: 'out', kind: 'file', file: { ...f.file, local: true }, at: Date.now(), status: 'delivered' }] },
  };
  const offline = { request: async () => { throw new Error('offline'); }, txt: async () => { throw new Error('offline'); } };
  const app = new Engine({ data, save: async () => {} }, offline, { appVersion: '0.1.4' });
  await app.start();
  await app.stop();
  await assert.rejects(app.openFile('kamran@beta.example', id('a')), /no longer available/);
});
