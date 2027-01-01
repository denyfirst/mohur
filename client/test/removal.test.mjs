// What a removed computer does with what it holds: one that another of the
// person's computers removed hides the conversations for a while, as the
// other may be the stolen one, and every other one deletes them at once. The
// server's answers are chosen by the test.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { HttpError } from '../src/core/net.mjs';
import { b64, sign, unb64, verify, ContextDevice, ContextOrg, ContextRemove } from '../src/core/proto.mjs';
import { heard } from '../src/core/time.mjs';

const DAY = 24 * 60 * 60 * 1000;
const NOW = Date.UTC(2026, 11, 20, 9);
const me = 'aylin@alpha.example';
const nigar = 'nigar@alpha.example';
const kamran = 'kamran@beta.example';

function keypair() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  return { pub: b64(publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey };
}
const alpha = keypair();

function identityKey() {
  const k = crypto.randomBytes(33);
  k[0] = 5;
  return b64(k);
}

const words = 'This computer was removed from your Mohur account on 20 December 2026, from another of your computers, LAPTOP.';
const old = 'This computer was removed from your Mohur account on 20 December 2026. It deleted your conversations.';

// app is Aylin's computer with a conversation, someone blocked and a message
// waiting to go out. Its server answers a sign-in with what gone gives.
function app(gone = () => ({ erase: true, error: old, held: { days: 7, text: words } }), { retention = 0, sentDir, store = {} } = {}) {
  const auth = keypair();
  const asked = [];
  let saves = 0;
  const doc = { v: 1, domain: 'alpha.example', name: 'Alpha LLC', server: 'mohur.alpha.example', key: alpha.pub };
  doc.sig = sign(alpha.privateKey, ContextOrg, doc.domain, doc.name, doc.server, doc.key);
  const e = new Engine({
    data: {
      v: 1, retention, orgs: { 'beta.example': { name: 'Beta', key: 'beta-key' } }, people: [{ address: nigar, name: 'Nigar', domain: 'alpha.example' }], notices: [],
      read: { [nigar]: NOW - DAY }, blocked: { [kamran]: NOW - DAY }, unblocked: { 'murad@beta.example': NOW - 2 * DAY },
      deleted: [{ with: nigar, dir: 'in', id: 'm0', at: NOW - DAY }],
      outbox: [{ to: nigar, payload: { id: 'o1', at: NOW, kind: 'text', text: 'SECRET waiting' } }],
      convs: { [nigar]: [
        { id: 'm1', dir: 'in', kind: 'text', text: 'SECRET old', at: NOW - 20 * DAY, received: NOW - 20 * DAY },
        { id: 'm2', dir: 'out', kind: 'file', file: { name: 'SECRET.pdf', size: 1, type: '', copy: true }, at: NOW - DAY, status: 'sent' },
        { id: 'o1', dir: 'out', kind: 'text', text: 'SECRET waiting', at: NOW, status: 'waiting' }] },
      signal: { sessions: { [`${nigar}.1`]: 'session' }, prekeys: { 1: 'one' }, signed: { 1: 's' }, kyber: { 1: 'k' }, kyberUsed: [], nextPreKey: 2 },
      pins: { [me]: { name: 'Aylin', devices: { 1: { identityKey: 'mine', issued: 1 } }, gone: {} }, [nigar]: { name: 'Nigar', devices: { 1: { identityKey: 'hers', issued: 1 } }, gone: {} } },
      me: { address: me, name: 'Aylin', device: 1, domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: alpha.pub, orgName: 'Alpha LLC',
        identity: 'private', auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })) },
    },
    save: async () => { saves++; },
    file: sentDir && path.join(sentDir, 'vault.bin'),
    ...store,
  }, {
    txt: async () => [`v=mohur1 server=${doc.server} key=${doc.key}`],
    request: async (method, url, opts = {}) => {
      const p = new URL(url).pathname;
      asked.push({ path: p, ...opts });
      if (p === '/.well-known/mohur') return doc;
      if (p === '/api/v1/session/challenge') return { nonce: 'n' };
      if (p === '/api/v1/session') {
        const body = gone();
        if (body) throw new HttpError(410, body.error, body);
        return { token: 't' };
      }
      if (p === '/api/v1/devices/link/ask') return { expires: 9 };
      if (p === '/api/v1/devices/link/result') {
        const k = e.vault.data.pending;
        const c = { address: me, name: 'Aylin', device: 4, identityKey: k.identityKey, authKey: k.authKey, issued: 9 };
        c.sig = sign(alpha.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued));
        return { state: 'added', cert: c };
      }
      if (p === '/api/v1/devices/remove' || p === '/api/v1/contacts') return {};
      throw new Error('not asked here: ' + p);
    },
  }, { label: 'DESKTOP', appVersion: '0.2.0' });
  return { e, asked, auth, saves: () => saves };
}

// told is an app whose server told it that it was removed.
async function told(...args) {
  const a = app(...args);
  await assert.rejects(a.e.signIn(), (err) => err.status === 410);
  return a;
}

// tidy runs what the app deletes in time, as it does when it starts.
async function tidy(e) {
  await e.start();
  await e.stop();
}

const secret = (x) => JSON.stringify(x ?? null).includes('SECRET');
const rejoin = async (e) => {
  await e.joinAgain();
  await e.askToAdd('alpha.example/ABCD-EFGH-IJKL-MNOP');
  await e.addedYet();
};

test('a computer another one removed deletes its keys, hides the conversations, and deletes them after the days its server gave', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const { e, asked, saves } = await told();
  assert.ok(saves() > 0);
  let s = e.snapshot();
  assert.equal(s.removed, words);
  assert.equal(s.held, NOW + 7 * DAY);
  assert.deepEqual([s.people, s.convs, s.added], [[], {}, []]);
  assert.ok(!secret(s), 'the window gets what is hidden');
  // The keys and what waited to go out are gone at once.
  const d = e.vault.data;
  assert.deepEqual(d.signal, { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 });
  assert.deepEqual([d.outbox, d.me.auth, d.me.identity], [[], undefined, undefined]);
  assert.equal(d.held.outbox, undefined);
  assert.ok(!JSON.stringify(d).includes('private'));
  assert.ok(secret(d.held.convs));
  const n = asked.length;
  await assert.rejects(e.sendText(nigar, 'still here?'), /removed from your Mohur account/);
  await assert.rejects(e.openFile(nigar, 'm2'));
  await tidy(e);
  assert.equal(asked.length, n, 'a removed app asked its server for something');

  t.mock.timers.setTime(NOW + 7 * DAY - 1);
  await tidy(e);
  assert.ok(secret(e.vault.data), 'deleted too early');
  t.mock.timers.setTime(NOW + 7 * DAY);
  const before = saves();
  await tidy(e);
  assert.ok(!secret(e.vault.data));
  assert.ok(saves() > before, 'the deletion was not saved');
  s = e.snapshot();
  assert.deepEqual([s.removed, s.held], [words, 0]);
});

test('joining again in time brings the hidden conversations back, with who is blocked and unblocked, what was deleted, and trusted', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const { e } = await told();
  await e.joinAgain();
  assert.deepEqual(e.snapshot(), { joined: false, kept: { org: 'Alpha LLC', domain: 'alpha.example', until: NOW + 7 * DAY } });
  await e.backToKept();
  assert.equal(e.snapshot().held, NOW + 7 * DAY);
  t.mock.timers.setTime(NOW + 7 * DAY - 1);
  await rejoin(e);
  const d = e.vault.data;
  assert.equal(d.me.device, 4);
  assert.deepEqual(d.convs[nigar].map((m) => [m.id, m.status]), [['m1', undefined], ['m2', 'sent'], ['o1', 'failed']]);
  assert.deepEqual([d.convs[nigar][0].seen, d.blocked, d.unblocked], [true, { [kamran]: NOW - DAY }, { 'murad@beta.example': NOW - 2 * DAY }]);
  assert.deepEqual(d.deleted, [{ with: nigar, dir: 'in', id: 'm0', at: NOW - DAY }]);
  assert.equal(d.pins[nigar].devices[1].identityKey, 'hers');
  assert.deepEqual(Object.keys(d.pins[me].devices), ['4']);
  assert.equal(d.orgs['beta.example'].key, 'beta-key');
  assert.deepEqual([d.held, d.kept, d.removed], [undefined, undefined, undefined]);
  assert.deepEqual([e.snapshot().held, e.snapshot().removed], [0, '']);
});

test('joining again too late, or another organization, brings nothing back', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const k = keys();
  const late = (await told(undefined, { store: k.store })).e;
  await late.joinAgain();
  await late.askToAdd('alpha.example/ABCD-EFGH-IJKL-MNOP');
  assert.equal(k.renewed, 1);
  t.mock.timers.setTime(NOW + 7 * DAY);
  await late.addedYet();
  assert.ok(!secret(late.vault.data));
  assert.equal(late.vault.data.held, undefined);
  assert.equal(k.renewed, 2, 'what was set aside went under the old key');

  // Set aside to join again and left there, they are deleted in time too.
  t.mock.timers.setTime(NOW);
  const left = (await told()).e;
  await left.joinAgain();
  await tidy(left);
  assert.ok(secret(left.vault.data));
  t.mock.timers.setTime(NOW + 7 * DAY);
  await tidy(left);
  assert.ok(!secret(left.vault.data));
  assert.deepEqual(left.snapshot(), { joined: false, kept: { org: 'Alpha LLC', domain: 'alpha.example', empty: true } });

  t.mock.timers.setTime(NOW);
  const elsewhere = (await told()).e;
  await elsewhere.joinAgain();
  elsewhere.vault.data.kept.me.domain = 'gamma.example';
  await elsewhere.askToAdd('alpha.example/ABCD-EFGH-IJKL-MNOP');
  await elsewhere.addedYet();
  assert.ok(!secret(elsewhere.vault.data));
});

test('only a server that says so in shape has anything held; everything else is deleted at once, or stays as the organization chose', async () => {
  for (const held of [undefined, null, 7, 'seven', {}, { days: 7 }, { text: words }, { days: 0, text: words }, { days: -1, text: words }, { days: 1.5, text: words },
    { days: 31, text: words }, { days: '7', text: words }, { days: 7, text: '' }, { days: 7, text: 5 }, { days: 7, text: 'x'.repeat(1001) }]) {
    const { e } = await told(() => ({ erase: true, error: old, held }));
    assert.ok(!secret(e.vault.data), JSON.stringify(held));
    assert.deepEqual([e.snapshot().removed, e.snapshot().held], [old, 0]);
  }
  // Without erase, as after leaving an organization that lets them stay.
  const { e } = await told(() => ({ error: 'Alpha LLC removed you.', held: { days: 7, text: words } }));
  assert.deepEqual([e.snapshot().removed, e.snapshot().held], ['Alpha LLC removed you.', 0]);
  assert.ok(secret(e.snapshot().convs));
});

test('what the organization no longer keeps is deleted from hidden conversations, and from those set aside, too', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const ids = (convs) => convs[nigar].map((m) => m.id);
  const { e } = await told(undefined, { retention: 30 });
  await tidy(e);
  assert.deepEqual(ids(e.vault.data.held.convs), ['m1', 'm2', 'o1']);
  const set = app(() => ({ error: 'Alpha LLC removed you.' }), { retention: 30 }).e;
  await assert.rejects(set.signIn());
  await set.joinAgain();
  e.vault.data.held.until += 30 * DAY;
  // Neither app hears its server any more: each counts the days it runs.
  const days = async (from, to, ...apps) => {
    for (let n = from; n <= to; n++) {
      t.mock.timers.setTime(NOW + n * DAY);
      for (const a of apps) await tidy(a);
    }
  };
  await days(1, 10, e, set);
  assert.deepEqual(ids(e.vault.data.held.convs), ['m1', 'm2', 'o1']);
  await days(11, 11, e, set);
  assert.deepEqual(ids(e.vault.data.held.convs), ['m2', 'o1']);
  assert.deepEqual(ids(set.vault.data.kept.convs), ['m2', 'o1']);
  await e.joinAgain();
  await days(12, 30, e);
  assert.deepEqual(ids(e.vault.data.kept.held.convs), ['o1']);
});

test('an app that has nothing left to bring back or delete does not say it has', async () => {
  const { e } = await told(() => ({ erase: true, error: old }));
  await e.joinAgain();
  assert.deepEqual(e.snapshot(), { joined: false, kept: { org: 'Alpha LLC', domain: 'alpha.example', empty: true } });
  e.vault.data.kept.me.domain = 'gamma.example';
  assert.equal((await e.askToAdd('alpha.example/ABCD-EFGH-IJKL-MNOP')).keptFate, undefined);
  // Hidden, but there was no conversation.
  const none = app();
  none.e.vault.data.convs = { [nigar]: [] };
  await assert.rejects(none.e.signIn());
  assert.equal(none.e.snapshot().held, 0);
});

test('an app that has not joined yet starts, and only tidies', async () => {
  const { e, asked } = app();
  const logged = [];
  e.log = (m) => logged.push(m);
  e.vault.data = null;
  await tidy(e);
  assert.deepEqual([logged, asked, e.running, e.snapshot()], [[], [], false, { joined: false }]);
});

test('copies of sent files stay as long as the hidden conversations do', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-removal-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.mkdirSync(path.join(dir, 'sent'));
  for (const id of ['m2', 'gone']) fs.writeFileSync(path.join(dir, 'sent', id), 'sealed');
  const copies = () => fs.readdirSync(path.join(dir, 'sent'));
  const { e } = await told(undefined, { sentDir: dir });
  assert.deepEqual(copies(), ['m2']);
  await e.joinAgain();
  await tidy(e);
  assert.deepEqual(copies(), ['m2']);
  t.mock.timers.setTime(NOW + 7 * DAY);
  await tidy(e);
  assert.deepEqual(copies(), []);
  // Removed by the admin, the copies go at once.
  fs.writeFileSync(path.join(dir, 'sent', 'm2'), 'sealed');
  await told(() => ({ erase: true, error: old }), { sentDir: dir });
  assert.deepEqual(copies(), []);
});

test('removing a computer is signed with this one\'s sign-in key, over both numbers', async () => {
  const { e, asked, auth } = app(() => null);
  await e.removeDevice(3);
  const r = asked.find((a) => a.path === '/api/v1/devices/remove');
  assert.deepEqual(r.body, { device: 3 });
  assert.ok(verify(auth.pub, r.sig, ContextRemove, me, '1', '3'));
  assert.ok(!verify(auth.pub, r.sig, ContextRemove, me, '3', '1'));
  for (const id of [0, -1, 1.5, '3', null]) await assert.rejects(e.removeDevice(id), /Choose a device/);
});

// keys counts how the app saved: under a new vault key, or under the old.
function keys({ renew = async () => true, fails = null } = {}) {
  const k = { renewed: 0, removed: 0 };
  k.store = {
    renew: async () => { k.renewed++; if (fails) throw fails; return renew(k.renewed); },
    remove: async () => { k.removed++; },
  };
  return k;
}

test('an erase is saved under a new vault key, and so is the end of what was held, so no copy from before opens', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const k = keys();
  const { e, saves } = await told(undefined, { store: k.store });
  assert.deepEqual([k.renewed, k.removed], [1, 0]);
  // What comes after is saved as before, under that key.
  e.vault.data.time = heard(NOW, NOW);
  t.mock.timers.setTime(NOW + 2 * 60 * 60000);
  const before = saves();
  await tidy(e);
  assert.deepEqual([k.renewed, saves() - before], [1, 1]);
  t.mock.timers.setTime(NOW + 7 * DAY);
  await tidy(e);
  assert.ok(!secret(e.vault.data));
  assert.equal(k.renewed, 2, 'what was held went under the old key');
  // Removed with no erase, the key stays.
  const kept = keys();
  await told(() => ({ error: old }), { store: kept.store });
  assert.equal(kept.renewed, 0);
});

test('a new vault key that could not be made is made at the next save', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const k = keys({ renew: async (n) => n > 1 });
  const { e } = await told(undefined, { store: k.store });
  assert.equal(k.renewed, 1);
  e.vault.data.time = heard(NOW, NOW);
  for (const h of [2, 4]) {
    t.mock.timers.setTime(NOW + h * 60 * 60000);
    await tidy(e);
  }
  assert.equal(k.renewed, 2, 'tried again until made, and not after');
});

test('an erase that cannot be written deletes the vault, unless something is held to come back', async (t) => {
  t.mock.timers.enable({ apis: ['Date'], now: NOW });
  const full = Object.assign(new Error('no space left on device'), { code: 'ENOSPC' });
  const k = keys({ fails: full });
  const { e } = await told(() => ({ erase: true, error: old }), { store: k.store });
  assert.deepEqual([k.renewed, k.removed], [1, 1]);
  assert.equal(e.snapshot().removed, old);
  // With something held, nothing is deleted: the save fails as it is.
  const h = keys({ fails: full });
  const a = app(undefined, { store: h.store });
  await assert.rejects(a.e.signIn(), /no space left/);
  assert.deepEqual([h.renewed, h.removed], [1, 0]);
});
