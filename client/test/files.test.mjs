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
import { actsAlone, canRun, cleanFileName, cutName, hidden, MAX_NAME, nameToSave } from '../src/core/files.mjs';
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
    // Blank characters that push the extension out of sight, or stand alone.
    ['invoice.pdf' + ch(0x3164).repeat(60) + '.exe', 'invoice.pdf.exe'],
    ['invoice.pdf' + ch(0x2800).repeat(60) + '.exe', 'invoice.pdf.exe'],
    ['invoice.pdf' + ' '.repeat(60) + '.exe', 'invoice.pdf .exe'],
    ['invoice.pdf' + (ch(0xa0) + ch(0x3000) + ch(0x200b) + ch(0x2003)).repeat(20) + '.exe', 'invoice.pdf .exe'],
    [ch(0x3000) + ch(0xa0) + 'a' + ch(0x2009) + 'b.txt' + ch(0x3000), 'a b.txt'],
    [ch(0xffa0) + ch(0x115f) + ch(0xfe0f) + ch(0xe0061) + ch(0xfffc) + ch(0x1d159), 'file'],
    // Half a character.
    ['a' + String.fromCharCode(0xd83d) + 'b.txt', 'ab.txt'],
    // A folder is drawn as its desktop.ini says.
    ['desktop.ini', '_desktop.ini'],
    ['Desktop.INI ', '_Desktop.INI'],
    ['desktop.ini.txt', 'desktop.ini.txt'],
    ['report. .', 'report'],
    ['notes.txt...', 'notes.txt'],
    ['  padded.txt  ', 'padded.txt'],
    ['...', 'file'],
    ['', 'file'],
    [ch(0x202e) + ch(0x200b), 'file'],
    [null, 'file'],
  ];
  for (const [given, want] of cases) assert.equal(cleanFileName(given), want, JSON.stringify(given));

  // No character that shows as nothing survives, wherever it is in Unicode,
  // and a letter, a digit or an emoji does.
  let dropped = 0;
  for (let cp = 0; cp <= 0x10ffff; cp++) {
    const c = ch(cp);
    if (!/[\p{C}\p{Z}\p{Default_Ignorable_Code_Point}]/u.test(c) || /[\p{Cn}\p{Co}\p{Zs}]/u.test(c)) continue;
    assert.equal(cleanFileName('x' + c + 'y.txt'), 'xy.txt', cp.toString(16));
    dropped++;
  }
  assert.ok(dropped > 2000, String(dropped));
  for (const c of 'aə9界ы🙂') assert.equal(cleanFileName('x' + c + 'y.txt'), 'x' + c + 'y.txt');
});

test('a long name fits Windows, counted as Windows counts, and keeps its extension', () => {
  const cases = [['a'.repeat(300) + '.txt', '.txt'], ['ə'.repeat(300) + '.pdf', '.pdf'], ['🙂'.repeat(200) + '.pdf', '.pdf'], ['x' + '🙂'.repeat(200) + '.pdf', '.pdf'],
    ['q'.repeat(400) + '.searchconnector-ms', '.searchconnector-ms'], ['x.' + 'y'.repeat(400), 'y'], ['a'.repeat(400), 'a'], ['CON.' + 'a'.repeat(400), 'a']];
  for (const [given, end] of cases) {
    const got = cleanFileName(given);
    assert.ok(got.length <= MAX_NAME && got.length >= MAX_NAME - 1 && got.endsWith(end) && got.isWellFormed(), given.slice(0, 5) + ' ' + got.length);
    assert.equal(cleanFileName(got), got);
  }
  assert.ok(cleanFileName('CON.' + 'a'.repeat(400)).startsWith('_CON.'));
  assert.equal(cutName('short.txt', 9), 'short.txt');
  assert.equal(cutName('longer .txt', 10), 'longer.txt');
  assert.equal(cutName('🙂🙂🙂', 5), '🙂🙂');
  assert.equal(cutName('abcd. efgh', 6), 'abcd');
});

// F18: the end that made the name harmless is what the cut takes off.
test('a long name cut to the room there is does not turn into one Windows acts on, or runs unsaid', () => {
  const folders = ['C:/Users/Aylin/Downloads', 'D:/' + 'd'.repeat(20), 'C:/' + 'd'.repeat(100), 'C:/' + 'd'.repeat(300)];
  let crafted = 0;
  for (const ext of ['.url', '.lnk', '.exe', '.js', '.scf', '.pif', '.{20D04FE0-3AEA-1069-A2D8-08002B30309D}']) {
    for (const end of ['. '.repeat(30) + 'Z', '.' + 'z'.repeat(80), ' '.repeat(60) + '.pdf']) {
      for (let long = 20; long < 260; long++) {
        const sent = 'Invoice'.padEnd(long, '_') + ext + end;
        for (const folder of folders) {
          const got = nameToSave(sent, folder);
          assert.equal(actsAlone(got), false, `${sent} in ${folder}`);
          assert.ok(!canRun(got) || canRun(cleanFileName(sent)), `${sent} in ${folder}`);
          assert.ok(got.length <= MAX_NAME && (folder.length > 190 || path.win32.join(folder, got).length <= 259));
          if (got.endsWith('.download')) crafted++;
        }
      }
    }
  }
  assert.ok(crafted > 50, String(crafted));
  // A program the window said is one stays one.
  assert.match(nameToSave('a'.repeat(300) + '.exe', folders[0]), /^a+\.exe$/);
});

test('what Windows runs says so, and what it acts on by itself is saved under a name it leaves alone', () => {
  const runs = ['setup.exe', 'Q4-figures.js', 'invoice.JSE', 'a.py', 'a.jar', 'console.msc', 'sheet.xll', 'office.rdp', 'x.settingcontent-ms', 'x.application',
    'patch.reg', 'disk.iso', 'disk.vhdx', 'tool.ps1', 'run.sh', '.exe', 'x.pdf.exe', 'theme.themepack'];
  const acts = ['Meeting.url', 'a.lnk', 'invoice.pdf.PIF', 'a.scf', 'a.appref-ms', 'a.library-ms', 'a.search-ms', 'a.searchConnector-ms', 'a.website', 'app.exe.local', '.url',
    'Files.{20D04FE0-3AEA-1069-A2D8-08002B30309D}'];
  const calm = ['plan.pdf', 'letter.docx', 'photo.jpeg', 'notes.txt', 'exe', 'readme', 'js', 'a.exe.txt', 'Meeting.url.download', 'a.{not-an-object}', 'file'];
  for (const n of runs) assert.deepEqual([canRun(n), actsAlone(n)], [true, false], n);
  for (const n of acts) assert.deepEqual([canRun(n), actsAlone(n)], [true, true], n);
  for (const n of calm) assert.deepEqual([canRun(n), actsAlone(n)], [false, false], n);
  // Every kind drawn as a program says so.
  for (const e of ['msi', 'msix', 'appx', 'bat', 'cmd', 'com', 'scr', 'vbs', 'vbe', 'wsf', 'wsh', 'hta', 'cpl', 'dll', 'sys', 'msp', 'apk', 'run', 'bin', 'appimage', 'xlam', 'ppam', 'chm']) {
    assert.deepEqual([fileKind('x.' + e).kind, canRun('x.' + e)], ['program', true], e);
  }

  const folder = 'C:/Users/Aylin/Downloads';
  for (const n of [...runs, ...calm]) assert.equal(nameToSave(n, folder), n);
  for (const n of acts) {
    assert.equal(nameToSave(n, folder), n + '.download');
    assert.equal(canRun(nameToSave(n, folder)), false, n);
  }
  // Cleaned first, so nothing hides behind the check.
  assert.equal(nameToSave('Meeting.u' + ch(0x200b) + 'rl. ', folder), 'Meeting.url.download');
  // The whole path stays short enough for other programs.
  for (const n of ['a'.repeat(300) + '.pdf', 'a'.repeat(300) + '.url', '🙂'.repeat(200) + '.pdf']) {
    const got = nameToSave(n, folder);
    const whole = path.win32.join(folder, got);
    assert.ok(whole.length <= 259 && whole.length >= 257 && got.isWellFormed() && /(\.pdf|\.url\.download)$/.test(got), got);
    // In a folder already too deep, the name stays one to know it by.
    assert.equal(nameToSave(n, 'C:/' + 'd'.repeat(300)).length, 64);
  }
});

test('the app ships no hidden or direction characters in its code', () => {
  const hiddenIn = (text) => [...text].some((c) => hidden(c) && c !== '\n' && c !== '\r' && c !== '\t');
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
  assert.deepEqual([shown[0].file.runs, shown[0].file.acts, shown[3].file.runs], [true, false, false]);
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
