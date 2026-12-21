// The vault file and its key: what a write that could not finish leaves,
// and changing to a new key so that no copy from before opens. The
// operating system's sealing is stood in for by the test.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { KeyFile, Vault } from '../src/core/vault.mjs';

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
  await assert.rejects(Vault.open(p.file, keyFile(p)), /vault key unavailable/);
  await assert.rejects(Vault.open(p.file, keyFile(p, { available: async () => false })), /no protected storage/);
  fs.writeFileSync(p.key, 'garbage');
  await assert.rejects(Vault.open(p.file, keyFile(p)), /cannot be unsealed/);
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
  fs.writeFileSync(path.join(p.dir, 'vault.bin.0a1b2c3d4e5f.tmp'), 'old');
  fs.writeFileSync(path.join(p.dir, 'notes.txt'), 'not ours');
  await v.remove();
  assert.deepEqual(names(p), ['notes.txt']);
  // The next start is a new app.
  assert.equal((await Vault.open(p.file, keyFile(p))).data, null);
});
