// The vault file and its key: what a write that could not finish leaves,
// and changing to a new key so that no copy from before opens. The
// operating system's sealing is stood in for by the test.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import fsp from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { KeyFile, Unopenable, Vault } from '../src/core/vault.mjs';

function place(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-vault-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  return { dir, file: path.join(dir, 'vault.bin'), key: path.join(dir, 'vault.key') };
}

// sealing stands in for Windows: a sealed key reads "sealed:" and the key;
// one sealed the old way asks to be sealed again.
const sealing = {
  available: async () => true,
  seal: async (text) => Buffer.from('sealed:' + text),
  unseal: async (sealed) => {
    const s = sealed.toString();
    const m = /^(sealed|older):([A-Za-z0-9+/=]+)$/.exec(s);
    if (!m) throw new Error('This key cannot be unsealed.');
    return { result: m[2], shouldReEncrypt: m[1] === 'older' };
  },
};
const keyFile = (p, over = {}) => new KeyFile(p.key, { ...sealing, ...over });
const temps = (p) => fs.readdirSync(p.dir).filter((n) => n.endsWith('.tmp'));
const names = (p) => fs.readdirSync(p.dir).sort();
const fixed = (k) => async () => k;

// blocked puts a folder where the vault goes, so that writing it fails.
function blocked(p) {
  fs.rmSync(p.file, { force: true });
  fs.mkdirSync(p.file);
}

test('a write that cannot finish leaves no copy behind', async (t) => {
  const p = place(t);
  const key = crypto.randomBytes(32);
  const v = await Vault.open(p.file, fixed(key));
  v.data = { secret: 'first' };
  await v.save();
  blocked(p);
  v.data = { secret: 'second' };
  await assert.rejects(v.save());
  assert.deepEqual(temps(p), []);
  // And a later save goes on.
  fs.rmSync(p.file, { recursive: true });
  await v.save();
  assert.equal((await Vault.open(p.file, fixed(key))).data.secret, 'second');
});

test('a write Windows holds up for a moment is tried again', { skip: process.platform !== 'win32' && 'renaming onto a folder fails at once here' }, async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, fixed(crypto.randomBytes(32)));
  v.data = { n: 1 };
  blocked(p);
  setTimeout(() => fs.rmSync(p.file, { recursive: true }), 60);
  await v.save();
  assert.ok(fs.statSync(p.file).isFile());
  assert.deepEqual(temps(p), []);
});

test('opening the vault deletes what earlier writes left, and nothing else', async (t) => {
  const p = place(t);
  const key = crypto.randomBytes(32);
  const v = await Vault.open(p.file, fixed(key));
  v.data = { secret: 'kept' };
  await v.save();
  const left = ['vault.bin.0a1b2c3d4e5f.tmp', 'vault.bin.ffffffffffff.tmp'];
  const others = ['vault.bin.ABCDEF012345.tmp', 'vault.bin.0a1b2c.tmp', 'vault.bin.0a1b2c3d4e5f.tmp.x', 'other.bin.0a1b2c3d4e5f.tmp', 'old-vault.bin.0a1b2c3d4e5f.tmp', 'vault.binx0a1b2c3d4e5f.tmp', 'vault.key.next.tmp'];
  for (const n of [...left, ...others]) fs.writeFileSync(path.join(p.dir, n), 'old');
  // The vault's name is taken as written, not as a pattern.
  const dotted = path.join(p.dir, 'vaultxbin.0a1b2c3d4e5f.tmp');
  fs.writeFileSync(dotted, 'old');
  assert.equal((await Vault.open(p.file, fixed(key))).data.secret, 'kept');
  assert.deepEqual(names(p), [...others, 'vault.bin', path.basename(dotted)].sort());
  // A vault not written yet sweeps too, and a folder that is not there yet is no error.
  fs.rmSync(p.file);
  fs.writeFileSync(path.join(p.dir, left[0]), 'old');
  assert.equal((await Vault.open(p.file, fixed(key))).data, null);
  assert.ok(!fs.existsSync(path.join(p.dir, left[0])));
  assert.equal((await Vault.open(path.join(p.dir, 'none', 'vault.bin'), fixed(key))).data, null);
});

test('the key is made once, sealed, read back, and sealed again when the system asks', async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, keyFile(p));
  v.data = { secret: 'one' };
  await v.save();
  const sealed = fs.readFileSync(p.key, 'utf8');
  assert.match(sealed, /^sealed:[A-Za-z0-9+/]{43}=$/);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'one');
  assert.equal(fs.readFileSync(p.key, 'utf8'), sealed);
  fs.writeFileSync(p.key, sealed.replace('sealed:', 'older:'));
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'one');
  assert.equal(fs.readFileSync(p.key, 'utf8'), sealed);
  // A key of the wrong length, no sealing, or one that does not unseal opens nothing.
  fs.writeFileSync(p.key, 'sealed:' + crypto.randomBytes(16).toString('base64'));
  await assert.rejects(Vault.open(p.file, keyFile(p)), (e) => e instanceof Unopenable && e.kind === 'key' && /not a key/.test(e.message));
  await assert.rejects(Vault.open(p.file, keyFile(p, { available: async () => false })), (e) => !(e instanceof Unopenable) && /no protected storage/.test(e.message));
  fs.writeFileSync(p.key, 'garbage');
  await assert.rejects(Vault.open(p.file, keyFile(p)), (e) => e instanceof Unopenable && e.kind === 'key' && /cannot be unsealed/.test(e.message));
});

// F7: Windows asks for a key to be sealed again, and that fails or stops.
test('a key that cannot be sealed again stays as it is, and the vault opens', async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, keyFile(p));
  v.data = { secret: 'kept' };
  await v.save();
  const older = fs.readFileSync(p.key, 'utf8').replace('sealed:', 'older:');
  fs.writeFileSync(p.key, older);
  const other = 'sealed:' + crypto.randomBytes(32).toString('base64');
  let there;
  const ways = {
    'sealing fails': async () => { there = fs.readFileSync(p.key, 'utf8'); throw new Error('no user store'); },
    'what was sealed does not open': async () => Buffer.from('garbage'),
    'what was sealed is another key': async () => Buffer.from(other),
    'nothing was sealed': async () => undefined,
  };
  for (const [way, seal] of Object.entries(ways)) {
    const lines = [];
    assert.equal((await Vault.open(p.file, keyFile(p, { seal, log: (m) => lines.push(m) }))).data.secret, 'kept', way);
    assert.equal(fs.readFileSync(p.key, 'utf8'), older, way);
    assert.equal(lines.length, 1, way);
    assert.match(lines[0], /^the vault key was not sealed again, and stays as it was: /);
    assert.ok(!lines[0].includes(older.slice(6)), 'the key itself is in no log');
  }
  assert.equal(there, older, 'nothing was written before the key was sealed');
  // The next start that can seal it does.
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'kept');
  assert.equal(fs.readFileSync(p.key, 'utf8'), older.replace('older:', 'sealed:'));
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
});

test('a key sealed again takes the old one\'s place only once it is written whole', async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, keyFile(p));
  v.data = { secret: 'kept' };
  await v.save();
  const older = fs.readFileSync(p.key, 'utf8').replace('sealed:', 'older:');
  fs.writeFileSync(p.key, older);
  // The file cannot take its place, as when the disk fails.
  let before;
  const rename = t.mock.method(fsp, 'rename', async (from, to) => {
    before = [path.basename(from), fs.readFileSync(from, 'utf8'), path.basename(to), fs.readFileSync(to, 'utf8')];
    throw Object.assign(new Error('EIO: i/o error, rename'), { code: 'EIO' });
  });
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'kept');
  rename.mock.restore();
  assert.match(before[0], /^vault\.key\.[0-9a-f]{12}\.tmp$/);
  assert.deepEqual(before.slice(1), [older.replace('older:', 'sealed:'), 'vault.key', older]);
  assert.equal(fs.readFileSync(p.key, 'utf8'), older);
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
  // What a stop right before that leaves goes at the next start: it holds a
  // key. So does one of the key being changed to.
  for (const n of ['vault.key.0a1b2c3d4e5f.tmp', 'vault.key.next.0a1b2c3d4e5f.tmp']) fs.writeFileSync(path.join(p.dir, n), 'sealed:');
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'kept');
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
});

test('a first key that would not open again is not kept, and never takes the place of another', async (t) => {
  const p = place(t);
  for (const seal of [async () => { throw new Error('no user store'); }, async () => Buffer.from('garbage')]) {
    await assert.rejects(Vault.open(p.file, keyFile(p, { seal })), (e) => !(e instanceof Unopenable));
    assert.deepEqual(names(p), []);
  }
  // Another start made one meanwhile.
  const theirs = 'sealed:' + crypto.randomBytes(32).toString('base64');
  const seal = async (text) => { fs.writeFileSync(p.key, theirs); return sealing.seal(text); };
  await assert.rejects(Vault.open(p.file, keyFile(p, { seal })), { code: 'EEXIST' });
  assert.equal(fs.readFileSync(p.key, 'utf8'), theirs);
});

test('a new key that cannot be read just now is not deleted while the vault may be under it', async (t) => {
  const p = place(t);
  const next = p.key + '.next';
  const kf = Object.assign(keyFile(p), { keep: async () => { throw new Error('stopped'); } });
  const v = await Vault.open(p.file, kf);
  v.data = { secret: 'renewed' };
  assert.equal(await v.renew(), true);
  const sealed = fs.readFileSync(next, 'utf8');
  const oldKey = fs.readFileSync(p.key, 'utf8');
  const there = () => [fs.readFileSync(p.key, 'utf8'), fs.readFileSync(next, 'utf8')];
  // Another program holds the file.
  const read = fsp.readFile;
  const busy = t.mock.method(fsp, 'readFile', async (f, ...rest) => {
    if (f === next) throw Object.assign(new Error('EBUSY: resource busy or locked'), { code: 'EBUSY' });
    return read(f, ...rest);
  });
  await assert.rejects(Vault.open(p.file, keyFile(p)), (e) => e.code === 'EBUSY' && !(e instanceof Unopenable));
  busy.mock.restore();
  assert.deepEqual(there(), [oldKey, sealed]);
  // Windows does not unseal it this time.
  const unseal = async (s) => { if (s.toString() === sealed) throw new Error('not now'); return sealing.unseal(s); };
  await assert.rejects(Vault.open(p.file, keyFile(p, { unseal })), (e) => e instanceof Unopenable);
  assert.deepEqual(there(), [oldKey, sealed]);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'renewed');
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
  // One the vault is not under goes, once the vault opened without it.
  await keyFile(p).make();
  const made = fs.readFileSync(next, 'utf8');
  const blind = async (s) => { if (s.toString() === made) throw new Error('not now'); return sealing.unseal(s); };
  assert.equal((await Vault.open(p.file, keyFile(p, { unseal: blind }))).data.secret, 'renewed');
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
});

test('a new key that would not open again is not changed to', async (t) => {
  const p = place(t);
  const kf = keyFile(p);
  const v = await Vault.open(p.file, kf);
  v.data = { n: 1 };
  await v.save();
  const oldKey = fs.readFileSync(p.key);
  kf.seal = async () => Buffer.from('garbage');
  v.data = { n: 2 };
  assert.equal(await v.renew(), false);
  assert.deepEqual(fs.readFileSync(p.key), oldKey);
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.n, 2);
});

test('a change in several steps is never saved in part, and holds up no save after it', async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, keyFile(p));
  v.data = { a: 0, b: 0 };
  await v.save();
  const saved = async () => { const { a, b } = (await Vault.open(p.file, keyFile(p))).data; return [a, b]; };
  let go;
  const gate = new Promise((r) => { go = r; });
  const change = v.together(async () => {
    v.data.a = 1;
    await gate;
    v.data.b = 1;
    return 'done';
  });
  let written = false;
  const save = v.save().then(() => { written = true; });
  await new Promise((r) => setTimeout(r, 100));
  assert.deepEqual([written, await saved()], [false, [0, 0]]);
  go();
  assert.equal(await change, 'done');
  await save;
  assert.deepEqual(await saved(), [1, 1]);
  // One that fails says so, and the next save is written all the same.
  await assert.rejects(v.together(async () => { throw new Error('no'); }), /^Error: no$/);
  v.data.a = 2;
  await v.save();
  assert.deepEqual(await saved(), [2, 1]);
});

test('a new key leaves no copy from before that opens, with either key', async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, keyFile(p));
  v.data = { secret: 'before' };
  await v.save();
  const copy = fs.readFileSync(p.file);
  const oldKey = fs.readFileSync(p.key);
  fs.writeFileSync(path.join(p.dir, 'vault.bin.0a1b2c3d4e5f.tmp'), copy);
  v.data = { secret: 'after' };
  assert.equal(await v.renew(), true);
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
  assert.notDeepEqual(fs.readFileSync(p.key), oldKey);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'after');
  fs.writeFileSync(p.file, copy);
  await assert.rejects(Vault.open(p.file, keyFile(p)));
  // Saves after it use the new key.
  const w = await Vault.open(path.join(p.dir, 'w.bin'), keyFile({ key: path.join(p.dir, 'w.key') }));
  w.data = { n: 1 };
  await w.renew();
  w.data = { n: 2 };
  await w.save();
  assert.equal((await Vault.open(w.file, keyFile({ key: path.join(p.dir, 'w.key') }))).data.n, 2);
});

test('a stop in the middle of a new key leaves the vault opening with one of the two', async (t) => {
  const p = place(t);
  const kf = keyFile(p);
  const v = await Vault.open(p.file, kf);
  v.data = { secret: 'state' };
  await v.save();
  const next = p.key + '.next';
  // Stopped before the vault was written: the old key opens it, the new one goes.
  await kf.make();
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'state');
  assert.ok(!fs.existsSync(next));
  // Stopped after the vault was written, before the new key took the old one's place.
  const oldKey = fs.readFileSync(p.key);
  const kept = keyFile(p, {});
  const stopped = Object.assign(kept, { keep: async () => { throw new Error('stopped'); } });
  const u = await Vault.open(p.file, stopped);
  u.data = { secret: 'renewed' };
  assert.equal(await u.renew(), true);
  assert.ok(fs.existsSync(next));
  assert.deepEqual(fs.readFileSync(p.key), oldKey);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'renewed');
  assert.ok(!fs.existsSync(next));
  assert.notDeepEqual(fs.readFileSync(p.key), oldKey);
  // A new key half written is no key, and goes; so does one of the wrong length.
  for (const half of ['sealed:', 'sealed:' + crypto.randomBytes(16).toString('base64')]) {
    fs.writeFileSync(next, half);
    assert.equal((await Vault.open(p.file, keyFile(p))).data.secret, 'renewed');
    assert.ok(!fs.existsSync(next));
  }
  // A new key with no vault goes too.
  fs.rmSync(p.file);
  await keyFile(p).make();
  assert.equal((await Vault.open(p.file, keyFile(p))).data, null);
  assert.ok(!fs.existsSync(next));
});

test('a new key not yet in place is put there before another is made', async (t) => {
  const p = place(t);
  let refuse = 1;
  const kf = keyFile(p);
  const keep = kf.keep.bind(kf);
  kf.keep = async () => { if (refuse-- > 0) throw new Error('busy'); return keep(); };
  const v = await Vault.open(p.file, kf);
  v.data = { n: 1 };
  await v.save();
  assert.equal(await v.renew(), true);
  const first = fs.readFileSync(p.key + '.next');
  // The next renewal keeps that key first; were it overwritten, a stop now
  // would leave a vault no key opens.
  v.data = { n: 2 };
  assert.equal(await v.renew(), true);
  assert.ok(!fs.existsSync(p.key + '.next'));
  assert.notDeepEqual(fs.readFileSync(p.key), first);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.n, 2);
  // While it cannot be kept, the vault is written under it, with no newer key.
  refuse = 1;
  kf.keep = async () => { throw new Error('busy'); };
  v.data = { n: 3 };
  assert.equal(await v.renew(), true);
  const pending = fs.readFileSync(p.key + '.next');
  v.data = { n: 4 };
  assert.equal(await v.renew(), false);
  assert.deepEqual(fs.readFileSync(p.key + '.next'), pending);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.n, 4);
});

test('a new key that cannot be made or used leaves the vault under the old one', async (t) => {
  const p = place(t);
  const kf = keyFile(p);
  const v = await Vault.open(p.file, kf);
  v.data = { n: 1 };
  await v.save();
  const oldKey = fs.readFileSync(p.key);
  kf.make = async () => { throw new Error('cannot seal'); };
  v.data = { n: 2 };
  assert.equal(await v.renew(), false);
  assert.deepEqual(fs.readFileSync(p.key), oldKey);
  assert.equal((await Vault.open(p.file, keyFile(p))).data.n, 2);
  // Made, but the vault cannot be written: the new key goes, and the old one still opens it.
  delete kf.make;
  blocked(p);
  await assert.rejects(v.renew());
  assert.deepEqual(names(p), ['vault.bin', 'vault.key']);
  assert.deepEqual(fs.readFileSync(p.key), oldKey);
  fs.rmSync(p.file, { recursive: true });
  await v.save();
  assert.equal((await Vault.open(p.file, keyFile(p))).data.n, 2);
  // A vault with a fixed key, in tests, is just written.
  const fk = fixed(crypto.randomBytes(32));
  const f = await Vault.open(path.join(p.dir, 'f.bin'), fk);
  f.data = { n: 1 };
  assert.equal(await f.renew(), true);
  assert.equal((await Vault.open(f.file, fk)).data.n, 1);
});

test('removing the vault deletes it, what writes left, and both keys', async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, keyFile(p));
  v.data = { secret: 'gone' };
  await v.save();
  await keyFile(p).make();
  for (const n of ['vault.bin', 'vault.key', 'vault.key.next']) fs.writeFileSync(path.join(p.dir, n + '.0a1b2c3d4e5f.tmp'), 'old');
  fs.writeFileSync(path.join(p.dir, 'notes.txt'), 'not ours');
  await v.remove();
  assert.deepEqual(names(p), ['notes.txt']);
  // The next start is a new app.
  assert.equal((await Vault.open(p.file, keyFile(p))).data, null);
});

// sealedVault writes a vault file that holds text under key, as the app
// writes one: what is no JSON still decrypts.
function sealedVault(file, key, text) {
  const iv = crypto.randomBytes(12);
  const c = crypto.createCipheriv('aes-256-gcm', key, iv);
  c.setAAD(Buffer.from('mohur/vault/v1'));
  const body = Buffer.concat([c.update(Buffer.from(text)), c.final()]);
  fs.writeFileSync(file, Buffer.concat([Buffer.from('MHV1'), iv, body, c.getAuthTag()]));
}
const unopenable = (kind, empty) => (e) => e instanceof Unopenable && e.kind === kind && e.empty === empty;

test('a vault this computer can no longer open is told apart from one it cannot read just now', async (t) => {
  const p = place(t);
  const key = crypto.randomBytes(32);
  // A key that does not unseal, with no vault written yet, and with one.
  fs.writeFileSync(p.key, 'sealed elsewhere');
  await assert.rejects(Vault.open(p.file, keyFile(p)), unopenable('key', true));
  fs.writeFileSync(p.file, 'anything');
  await assert.rejects(Vault.open(p.file, keyFile(p)), unopenable('key', false));
  fs.writeFileSync(p.key, 'sealed:' + crypto.randomBytes(31).toString('base64'));
  await assert.rejects(Vault.open(p.file, keyFile(p)), unopenable('key', false));
  await assert.rejects(Vault.open(p.file, fixed(Buffer.alloc(16))), unopenable('key', false));
  // A file that is no vault, does not open with its key, or holds no state.
  for (const raw of ['', 'MHV1', 'not a vault at all, and long enough to be one']) {
    fs.writeFileSync(p.file, raw);
    await assert.rejects(Vault.open(p.file, fixed(key)), unopenable('vault', false), JSON.stringify(raw));
  }
  sealedVault(p.file, crypto.randomBytes(32), '{}');
  await assert.rejects(Vault.open(p.file, fixed(key)), unopenable('vault', false));
  sealedVault(p.file, key, 'not JSON');
  await assert.rejects(Vault.open(p.file, fixed(key)), unopenable('vault', false));
  sealedVault(p.file, key, '{"ok":1}');
  assert.deepEqual((await Vault.open(p.file, fixed(key))).data, { ok: 1 });
  // What cannot be read just now is not one: the key or the vault a folder.
  fs.rmSync(p.file);
  fs.mkdirSync(p.file);
  await assert.rejects(Vault.open(p.file, fixed(key)), (e) => !(e instanceof Unopenable) && !!e.code);
  fs.rmSync(p.key);
  fs.mkdirSync(p.key);
  await assert.rejects(Vault.open(path.join(p.dir, 'v.bin'), keyFile(p)), (e) => !(e instanceof Unopenable) && !!e.code);
});

const NOW = Date.UTC(2026, 11, 21, 10, 30, 0, 123);
const DAY = 86400000;
const asked = (answer) => {
  const a = async (e) => { a.seen.push(e); return answer; };
  a.seen = [];
  return a;
};
const tree = (dir) => fs.readdirSync(dir, { recursive: true }).map((n) => n.replace(/\\/g, '/')).sort();

test('a vault that cannot be opened, with none written, begins anew without asking', async (t) => {
  const p = place(t);
  fs.writeFileSync(p.key, 'sealed elsewhere');
  fs.mkdirSync(path.join(p.dir, 'sent'));
  fs.writeFileSync(path.join(p.dir, 'sent', 'm1'), 'copy');
  const ask = asked(false);
  const logged = [];
  const v = await Vault.start(p.file, keyFile(p), { ask, also: [path.join(p.dir, 'sent')], log: (m) => logged.push(m), clock: () => NOW });
  assert.equal(ask.seen.length, 0);
  assert.equal(v.data, null);
  assert.deepEqual(tree(path.join(p.dir, 'set-aside')), ['2026-12-21T10-30-00-123Z', '2026-12-21T10-30-00-123Z/sent', '2026-12-21T10-30-00-123Z/sent/m1', '2026-12-21T10-30-00-123Z/vault.key']);
  assert.match(logged.join(), /set aside in .*set-aside.2026-12-21T10-30-00-123Z: The vault key does not unseal/);
  // The new key is made, and opens what is written next.
  v.data = { n: 1 };
  await v.save();
  assert.equal((await Vault.start(p.file, keyFile(p), { ask, clock: () => NOW })).data.n, 1);
  assert.equal(ask.seen.length, 0);
});

test('with a vault, the person is asked: no leaves everything, yes sets it all aside and begins anew', async (t) => {
  const p = place(t);
  const v = await Vault.open(p.file, keyFile(p));
  v.data = { secret: 'kept' };
  await v.save();
  await keyFile(p).make();
  fs.writeFileSync(path.join(p.dir, 'vault.bin.0a1b2c3d4e5f.tmp'), 'copy');
  fs.mkdirSync(path.join(p.dir, 'sent'));
  fs.writeFileSync(path.join(p.dir, 'notes.txt'), 'not ours');
  fs.writeFileSync(p.key, 'sealed elsewhere');
  const before = names(p);
  const no = asked(false);
  assert.equal(await Vault.start(p.file, keyFile(p), { ask: no, also: [path.join(p.dir, 'sent')], clock: () => NOW }), null);
  assert.deepEqual(no.seen.map((e) => [e.kind, e.empty]), [['key', false]]);
  assert.deepEqual(names(p), before);
  const yes = asked(true);
  const w = await Vault.start(p.file, keyFile(p), { ask: yes, also: [path.join(p.dir, 'sent'), path.join(p.dir, 'none')], clock: () => NOW });
  assert.equal(yes.seen.length, 1);
  assert.equal(w.data, null);
  assert.deepEqual(names(p), ['notes.txt', 'set-aside', 'vault.key']);
  const stamp = '2026-12-21T10-30-00-123Z';
  assert.deepEqual(tree(path.join(p.dir, 'set-aside')), [stamp, `${stamp}/sent`, `${stamp}/vault.bin`, `${stamp}/vault.bin.0a1b2c3d4e5f.tmp`, `${stamp}/vault.key`, `${stamp}/vault.key.next`]);
  assert.equal(fs.readFileSync(path.join(p.dir, 'set-aside', stamp, 'vault.key'), 'utf8'), 'sealed elsewhere');
  // A damaged vault asks the same, and a second setting aside in the same
  // moment gets its own folder.
  fs.writeFileSync(p.file, 'damaged');
  const again = asked(true);
  assert.equal((await Vault.start(p.file, keyFile(p), { ask: again, clock: () => NOW })).data, null);
  assert.deepEqual(again.seen.map((e) => [e.kind, e.empty]), [['vault', false]]);
  assert.deepEqual(fs.readdirSync(path.join(p.dir, 'set-aside')).sort(), [stamp, `${stamp}-1`]);
  // What cannot be read just now is not asked about.
  const not = asked(true);
  await assert.rejects(Vault.start(p.file, keyFile(p, { available: async () => false }), { ask: not }), /no protected storage/);
  assert.equal(not.seen.length, 0);
});

test('what was set aside is deleted 30 days after, and nothing else there', async (t) => {
  const p = place(t);
  const aside = path.join(p.dir, 'set-aside');
  const made = { '2026-11-21T10-30-00-122Z': 'past', '2026-11-21T10-30-00-124Z-1': 'kept', '2026-11-21T10-30-00-123Z': 'past', 'notes': 'kept', '2026-11-21T10-30-00-123Z.bak': 'kept', '2026-13-01T00-00-00-000Z': 'kept', '2026-02-31T00-00-00-000Z': 'kept', '2026-11-21T10-30-00-123Z-100': 'kept' };
  for (const n of Object.keys(made)) {
    fs.mkdirSync(path.join(aside, n), { recursive: true });
    fs.writeFileSync(path.join(aside, n, 'vault.bin'), 'old');
  }
  await Vault.start(p.file, fixed(crypto.randomBytes(32)), { ask: asked(false), clock: () => NOW });
  assert.deepEqual(fs.readdirSync(aside).sort(), Object.keys(made).filter((n) => made[n] === 'kept').sort());
  // Once none is left, the folder goes too.
  await Vault.start(p.file, fixed(crypto.randomBytes(32)), { ask: asked(false), clock: () => NOW + 400 * DAY });
  assert.deepEqual(fs.readdirSync(aside).sort(), ['2026-02-31T00-00-00-000Z', '2026-11-21T10-30-00-123Z-100', '2026-11-21T10-30-00-123Z.bak', '2026-13-01T00-00-00-000Z', 'notes']);
  for (const n of fs.readdirSync(aside)) fs.rmSync(path.join(aside, n), { recursive: true });
  await Vault.start(p.file, fixed(crypto.randomBytes(32)), { ask: asked(false), clock: () => NOW });
  assert.ok(!fs.existsSync(aside));
});
