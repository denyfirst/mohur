// Blocking on every device of a person. Each change goes to their other
// devices with its time, and the latest one wins in whatever order they come
// (C71); the whole list goes to a device added later and to one that missed a
// change (C70); what waits for someone blocked does not go (C36); someone
// blocked leaves no line in the conversation (S32); and a removed app passes
// nothing on (C73). Every device here is an app with real libsignal keys.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { HttpError, Unreachable } from '../src/core/net.mjs';
import { aylin, nigar, DAY, MIN, world } from '../testing/world.mjs';

const NOW = Date.UTC(2026, 11, 20, 9);
const HOUR = 60 * MIN;
const BEFORE = 'You blocked this person before this was sent.';

const blocks = (w) => Object.keys(w.e.vault.data.blocked || {});
const sent = (w) => w.sends.length;
const down = (w) => { w.refuse = () => { throw new Unreachable('connect ECONNREFUSED'); }; };
const up = (w) => { w.refuse = () => {}; };
const kinds = (w) => w.e.vault.data.outbox.map((item) => `${item.to.split('@')[0]}:${item.payload.kind}`);

// two is Aylin with two computers and Nigar, all of them having read the
// contacts, and the server giving the time.
async function two() {
  const s = world(NOW);
  s.date = NOW;
  s.A2 = s.add(aylin, 2);
  for (const w of [s.A, s.A2, s.N1, s.N2]) await w.e.syncContacts();
  for (const w of [s.A, s.A2]) await w.e.passBlocks();
  return s;
}

// later moves every clock on, the server's too.
const later = (s, ms) => { s.now += ms; s.date = s.now; };

test('a computer added later is given whom the person blocked, at once and before anything from them', async () => {
  const s = world(NOW);
  s.date = NOW;
  await s.A.e.syncContacts();
  await s.N1.e.syncContacts();
  await s.A.e.block(nigar);
  // With no other computer nothing is sent, now or later.
  await s.A.e.passBlocks();
  later(s, 8 * DAY);
  await s.A.e.passBlocks();
  assert.equal(sent(s.A), 0);

  const A2 = s.add(aylin, 2);
  await s.A.e.syncContacts();
  await s.A.e.passBlocks();
  assert.deepEqual(s.A.last().to, ['aylin.2']);
  await s.A.e.passBlocks();
  assert.equal(sent(s.A), 1, 'given once');
  await A2.e.syncContacts();
  await A2.e.pollOnce();
  assert.deepEqual(blocks(A2), [nigar]);
  assert.equal(A2.e.snapshot().people.find((p) => p.address === nigar).blocked, true);

  // On the new computer nothing from Nigar is kept, and she hears of nothing.
  await s.N1.e.syncContacts();
  await s.N1.e.sendText(aylin, 'Salam.');
  await A2.e.pollOnce();
  await s.A.e.pollOnce();
  assert.deepEqual([A2.conv(nigar), s.A.conv(nigar)], [[], []]);
  await s.N1.e.pollOnce();
  assert.equal(s.N1.conv(aylin).at(-1).status, 'sent');
});

test('approving a computer gives it the blocks with the same step', async () => {
  const s = world(NOW);
  s.date = NOW;
  await s.A.e.syncContacts();
  await s.A.e.block(nigar);
  await s.A.e.passBlocks();
  // The engine adds a computer: the test stands in for the server's answers.
  const request = s.A.e.net.request;
  s.A.e.net.request = async (method, url, opts) => {
    const path = new URL(url).pathname;
    if (path === '/api/v1/devices/link') return { code: 'alpha.example/ABCD-EFGH-JKLM-NPQR', link: 'L1' };
    if (path === '/api/v1/devices/link/approve') {
      s.add(aylin, 2);
      return { device: 2 };
    }
    return request(method, url, opts);
  };
  await s.A.e.showCode();
  const asked = { label: 'LAPTOP', identityKey: s.devices[`${aylin}.1`].cert.identityKey, authKey: s.devices[`${aylin}.1`].cert.authKey };
  s.A.e.net.request = ((inner) => async (method, url, opts) => (new URL(url).pathname === '/api/v1/devices/link' && method === 'GET' ? { link: 'L1', asked } : inner(method, url, opts)))(s.A.e.net.request);
  assert.equal((await s.A.e.codeAnswered()).state, 'asked');
  await s.A.e.approveCode();
  assert.deepEqual(s.A.last().to, ['aylin.2']);
  const A2 = s.devices[`${aylin}.2`];
  await A2.e.syncContacts();
  await A2.e.pollOnce();
  assert.deepEqual(blocks(A2), [nigar]);
});

test('a computer that missed a change has it within a week, by either clock', async () => {
  const s = await two();
  // What is so already changes nothing and is told to no one.
  await s.A.e.unblock(nigar);
  assert.equal(sent(s.A), 0);
  assert.equal(s.A.e.vault.data.unblocked, undefined);
  await s.A.e.block(nigar);
  await s.A.e.block(nigar);
  assert.equal(sent(s.A), 1);
  // The server lost it, as after 30 days.
  s.box[`${aylin}.2`].length = 0;
  await s.A2.e.pollOnce();
  assert.deepEqual(blocks(s.A2), []);
  const n = sent(s.A);
  later(s, 7 * DAY - MIN);
  await s.A.e.passBlocks();
  assert.equal(sent(s.A), n, 'not before a week');
  later(s, MIN);
  await s.A.e.passBlocks();
  assert.equal(sent(s.A), n + 1);
  await s.A2.e.pollOnce();
  assert.deepEqual(blocks(s.A2), [nigar]);

  // A clock put back by a week does it too, and so does a change of devices.
  s.A.now = s.now - 7 * DAY;
  await s.A.e.passBlocks();
  assert.equal(sent(s.A), n + 2);
  delete s.A.now;
  s.add(aylin, 3);
  await s.A.e.syncContacts();
  await s.A.e.passBlocks();
  assert.deepEqual(s.A.last().to, ['aylin.2', 'aylin.3']);

  // An unblocking that was missed comes the same way.
  await s.A2.e.pollOnce();
  await s.A.e.unblock(nigar);
  s.box[`${aylin}.2`].length = 0;
  later(s, 7 * DAY);
  await s.A.e.passBlocks();
  await s.A2.e.pollOnce();
  assert.deepEqual(blocks(s.A2), []);
});

test('the app passes the list on as it runs', async () => {
  const s = world(NOW);
  s.date = NOW;
  await s.A.e.syncContacts();
  await s.A.e.block(nigar);
  const A2 = s.add(aylin, 2);
  const e = s.A.e;
  e.refreshKeys = async () => {};
  const { request } = e.net;
  let polls = 0;
  e.net.request = async (method, url, opts) => {
    if (url.endsWith('/api/v1/inbox?wait=1')) {
      if (++polls === 2) e.running = false;
      await new Promise((r) => setTimeout(r, 1));
    }
    return request(method, url, opts);
  };
  await e.start();
  await e.loop;
  await e.stop();
  await A2.e.syncContacts();
  await A2.e.pollOnce();
  assert.deepEqual(blocks(A2), [nigar]);
});

test('the latest change wins, in whatever order the changes come', async () => {
  const s = await two();
  await s.A.e.block(nigar);
  await s.A2.e.pollOnce();
  // The laptop unblocks at 10:00, and it reaches the desktop late. At 11:00
  // the desktop unblocks and blocks again.
  later(s, HOUR);
  await s.A2.e.unblock(nigar);
  later(s, HOUR);
  const held = s.box[`${aylin}.1`].splice(0);
  await s.A.e.unblock(nigar);
  later(s, MIN);
  await s.A.e.block(nigar);
  s.box[`${aylin}.1`].push(...held);
  await s.A.e.pollOnce();
  await s.A2.e.pollOnce();
  assert.deepEqual([blocks(s.A), blocks(s.A2)], [[nigar], [nigar]]);

  // The whole lists cross: each keeps what is latest.
  later(s, 8 * DAY);
  await s.A2.e.unblock(nigar);
  await s.A.e.passBlocks();
  await s.A2.e.passBlocks();
  await s.A.e.pollOnce();
  await s.A2.e.pollOnce();
  assert.deepEqual([blocks(s.A), blocks(s.A2)], [[], []]);
  assert.deepEqual(Object.keys(s.A.e.vault.data.unblocked), [nigar]);
});

// F15: dated by the days it counted, a block made after ten days away would
// be older than an unblocking made five days before it.
test('a block made after days closed or asleep, with no network, outlasts an unblocking made before it', async () => {
  for (const closed of [true, false]) {
    for (const off of [0, 365 * DAY, -365 * DAY]) {
      const s = await two();
      s.A.now = NOW + off;
      await s.A.e.syncContacts(true);
      later(s, 5 * DAY);
      await s.A2.e.block(nigar);
      later(s, MIN);
      await s.A2.e.unblock(nigar);
      later(s, 5 * DAY);
      s.A.now = s.now + off;
      if (closed) s.A.e = new Engine({ data: s.A.e.vault.data, save: async () => {} }, s.A.e.net, { appVersion: '0.2.0', clock: () => s.A.now, ticks: () => s.now });
      down(s.A);
      await s.A.e.block(nigar);
      // By its own clock when that is behind: no more is known then.
      const at = s.now + Math.min(off, 0);
      assert.equal(s.A.e.vault.data.blocked[nigar], at, `${closed} ${off / DAY}`);
      if (off < 0) continue;
      up(s.A);
      later(s, MIN);
      s.A.now = s.now + off;
      await s.A.e.pollOnce();
      await s.A.e.flushOutbox();
      await s.A2.e.pollOnce();
      assert.deepEqual([blocks(s.A), blocks(s.A2)], [[nigar], [nigar]], `${closed} ${off / DAY}`);
    }
  }
});

test('a computer whose clock is a year ahead, or behind, decides nothing for good', async () => {
  for (const off of [365 * DAY, -365 * DAY]) {
    const s = await two();
    s.A2.now = NOW + off;
    await s.A2.e.block(nigar);
    await s.A.e.pollOnce();
    assert.deepEqual(blocks(s.A), [nigar]);
    later(s, MIN);
    s.A2.now = s.now + off;
    await s.A.e.unblock(nigar);
    await s.A2.e.pollOnce();
    assert.deepEqual([blocks(s.A), blocks(s.A2)], [[], []], String(off));
    // And the next change there still counts.
    later(s, MIN);
    s.A2.now = s.now + off;
    await s.A2.e.block(nigar);
    await s.A.e.pollOnce();
    assert.deepEqual(blocks(s.A), [nigar], String(off));
  }
});

test('a time far ahead from another computer is taken as a day ahead, and two changes at one moment leave the person blocked', async () => {
  const s = await two();
  await s.A2.raw(aylin, 1, { v: 1, kind: 'block', id: 'far-ahead-000000', to: nigar, on: true, at: 8.64e15 });
  await s.A.e.pollOnce();
  assert.equal(s.A.e.vault.data.blocked[nigar], NOW + DAY);
  await s.A.e.unblock(nigar);
  assert.deepEqual(blocks(s.A), []);
  assert.equal(s.A.e.vault.data.unblocked[nigar], NOW + DAY + 1);
  // A change dated as the last one: blocking wins, unblocking does not.
  later(s, MIN);
  const at = NOW + DAY + 1;
  await s.A2.raw(aylin, 1, { v: 1, kind: 'block', id: 'same-time-on-000', to: nigar, on: true, at });
  await s.A2.raw(aylin, 1, { v: 1, kind: 'block', id: 'same-time-off-00', to: nigar, on: false, at });
  await s.A.e.pollOnce();
  assert.deepEqual(blocks(s.A), [nigar]);
  // An older one changes nothing.
  await s.A2.raw(aylin, 1, { v: 1, kind: 'block', id: 'older-off-000000', to: nigar, on: false, at: at - 1 });
  await s.A.e.pollOnce();
  assert.deepEqual(blocks(s.A), [nigar]);
  // A vault from a clock that was ahead holds no time two days past both
  // clocks; up to then it may be a change's.
  s.A.e.vault.data.blocked[nigar] = s.now + 2 * DAY;
  await s.A.e.syncContacts();
  assert.equal(s.A.e.vault.data.blocked[nigar], s.now + 2 * DAY);
  s.A.e.vault.data.blocked[nigar] = s.now + 400 * DAY;
  await s.A.e.syncContacts();
  assert.equal(s.A.e.vault.data.blocked[nigar], s.now + DAY);
});

test('from a computer no longer the person\'s a block is taken, unblocking is not', async () => {
  const s = await two();
  await s.A2.raw(aylin, 1, { v: 1, kind: 'block', id: 'before-it-went-0', to: nigar, on: true, at: NOW });
  await s.A.e.pollOnce();
  s.listed[aylin] = [1];
  await s.A.e.syncContacts();
  later(s, MIN);
  await s.A2.raw(aylin, 1, { v: 1, kind: 'block', id: 'gone-unblock-000', to: nigar, on: false, at: s.now });
  await s.A2.raw(aylin, 1, { v: 1, kind: 'blocks', id: 'gone-list-000000', list: [{ to: nigar, on: false, at: s.now }, { to: 'kamran@beta.example', on: true, at: s.now }] });
  await s.A.e.pollOnce();
  assert.deepEqual(blocks(s.A).sort(), ['kamran@beta.example', nigar]);
  assert.equal(s.A.e.vault.data.unblocked, undefined);
});

test('a list from another computer gives each change that reads as one, and at most 500', async () => {
  const s = await two();
  const at = NOW;
  const list = [
    { to: nigar, on: true, at },
    { to: aylin, on: true, at },
    { to: 'not an address', on: true, at },
    { to: '__proto__', on: true, at },
    { to: 'a@' + 'b'.repeat(300) + '.example', on: true, at },
    { to: 'leyla@beta.example', on: 'yes', at },
    { to: 'leyla@beta.example', on: true, at: String(at) },
    { to: 'leyla@beta.example', on: true, at: -1 },
    { to: 'leyla@beta.example', on: true, at: 0 },
    { to: 'leyla@beta.example', on: true, at: at + 0.5 },
    { to: 'leyla@beta.example', on: true },
    null,
    'murad@beta.example',
  ];
  for (let i = list.length; i < 500; i++) list.push({ to: `user${i}@beta.example`, on: false, at });
  list.push({ to: 'past500@beta.example', on: true, at });
  await s.A2.raw(aylin, 1, { v: 1, kind: 'blocks', id: 'odd-list-0000000', list });
  await s.A2.raw(aylin, 1, { v: 1, kind: 'blocks', id: 'no-list-00000000', list: 'all' });
  await s.A.e.pollOnce();
  assert.deepEqual(blocks(s.A), [nigar]);
  assert.equal(Object.keys(s.A.e.vault.data.unblocked).length, 500 - 13);
  // A single change that does not read as one is dropped, as before.
  for (const odd of [{ to: nigar, on: false }, { to: nigar, on: false, at: 'now' }, { to: aylin, on: true, at }, { on: false, at: at + 1 }]) {
    await s.A2.raw(aylin, 1, { v: 1, kind: 'block', id: 'odd-' + Math.random().toString(36).slice(2, 14), ...odd });
  }
  await s.A.e.pollOnce();
  assert.deepEqual(blocks(s.A), [nigar]);
  assert.equal(s.A.logged.filter((l) => /could not be opened: unknown payload/.test(l)).length, 5);
});

test('what waits for someone blocked does not go: receipts are dropped, messages show as not sent', async () => {
  const s = await two();
  await s.N1.e.sendText(aylin, 'Are you there?');
  down(s.A);
  await s.A.e.pollOnce();
  await s.A.e.markRead(nigar);
  await s.A.e.sendText(nigar, 'Yes.');
  assert.deepEqual(kinds(s.A).filter((k) => k.startsWith('nigar')), ['nigar:receipt', 'nigar:read', 'nigar:text']);
  await s.A.e.block(nigar);
  assert.deepEqual(kinds(s.A).filter((k) => k.startsWith('nigar')), []);
  const mine = s.A.conv(nigar).find((m) => m.dir === 'out');
  assert.deepEqual([mine.status, mine.reason], ['failed', BEFORE]);
  up(s.A);
  later(s, MIN);
  await s.A.e.flushOutbox();
  await s.N1.e.pollOnce();
  assert.equal(s.N1.conv(aylin).at(-1).status, 'sent', 'Nigar heard nothing');
  // Unblocking sends nothing that waited before.
  await s.A.e.unblock(nigar);
  await s.A.e.flushOutbox();
  await s.N1.e.pollOnce();
  assert.equal(s.N1.conv(aylin).at(-1).status, 'sent');
});

test('a block from another computer drops what waits here, and what came with it gets no receipt', async () => {
  const s = await two();
  await s.N1.e.sendText(aylin, 'First.');
  down(s.A);
  await s.A.e.pollOnce();
  assert.deepEqual(kinds(s.A), ['nigar:receipt']);
  up(s.A);
  // In one batch: a message from Nigar, then the laptop's block of her.
  await s.N1.e.sendText(aylin, 'Second.');
  await s.A2.e.block(nigar);
  await s.A.e.pollOnce();
  assert.deepEqual(kinds(s.A), []);
  later(s, MIN);
  await s.A.e.flushOutbox();
  await s.N1.e.pollOnce();
  assert.deepEqual(s.N1.conv(aylin).map((m) => m.status), ['sent', 'sent']);
});

test('an older app\'s outbox loses what waits for someone it blocked, as it starts', async () => {
  const s = await two();
  await s.N1.e.sendText(aylin, 'Hello.');
  down(s.A);
  await s.A.e.pollOnce();
  await s.A.e.sendText(nigar, 'Hi.');
  // An app of version 0.2.0 kept them when it blocked.
  const data = s.A.e.vault.data;
  data.blocked = { [nigar]: NOW };
  const again = new Engine({ data, save: async () => {} }, s.A.e.net, { clock: () => s.now, ticks: () => s.now });
  assert.deepEqual(again.vault.data.outbox, []);
  assert.deepEqual(again.snapshot().convs[nigar].filter((m) => m.dir === 'out').map((m) => [m.status, m.reason]), [['failed', BEFORE]]);
});

test('someone blocked leaves no line in the conversation and does not move it up', async () => {
  const s = await two();
  await s.N1.e.sendText(aylin, 'Salam.');
  await s.A.e.pollOnce();
  await s.A.e.block(nigar);
  const before = s.A.e.snapshot().people.find((p) => p.address === nigar);
  later(s, HOUR);
  for (let i = 0; i < 3; i++) s.box[`${aylin}.1`].push({ id: crypto.randomUUID(), from: nigar, fromDevice: 1, fromCert: s.N1.cert, type: 2, body: 'AAAA' });
  await s.A.e.pollOnce();
  // A device Nigar adds is told of, but the conversation stays where it was.
  s.add(nigar, 3);
  await s.A.e.syncContacts();
  const texts = s.A.texts(nigar);
  assert.equal(texts.filter((t) => /could not be opened/.test(t)).length, 0);
  assert.equal(texts.at(-1), 'Nigar Quliyeva added a device. It was confirmed by alpha.example.');
  const now = s.A.e.snapshot().people.find((p) => p.address === nigar);
  assert.deepEqual([now.lastAt, now.last, now.unread], [before.lastAt, 'Salam.', 0]);
  // Unblocked, such a message leaves its line again.
  await s.A.e.unblock(nigar);
  s.box[`${aylin}.1`].push({ id: crypto.randomUUID(), from: nigar, fromDevice: 1, fromCert: s.N1.cert, type: 2, body: 'AAAA' });
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'A message could not be opened and was dropped.');
  assert.equal(s.A.e.snapshot().people.find((p) => p.address === nigar).lastAt, s.now);
});

test('a removed app passes nothing on and keeps only messages waiting', async () => {
  const s = await two();
  await s.N1.e.sendText(aylin, 'Read me.');
  down(s.A);
  await s.A.e.pollOnce();
  await s.A.e.sendText(nigar, 'Waiting.');
  await s.A.e.block('kamran@beta.example');
  assert.deepEqual(kinds(s.A).sort(), ['aylin:block', 'nigar:receipt', 'nigar:text']);
  // The server says this computer was removed, keeping its conversations.
  s.A.e.token = null;
  const request = s.A.e.net.request;
  s.A.e.net.request = async (method, url, opts) => {
    if (new URL(url).pathname === '/api/v1/session') throw new HttpError(410, 'This computer was removed from your Mohur account.', { error: 'removed' });
    return request(method, url, opts);
  };
  await assert.rejects(s.A.e.signIn(), (e) => e.status === 410);
  assert.deepEqual(kinds(s.A), ['nigar:text']);
  // Reading, blocking and the weekly list leave nothing to send.
  await s.N1.e.sendText(aylin, 'More.');
  await s.A.e.markRead(nigar);
  await s.A.e.unblock('kamran@beta.example');
  await s.A.e.block('leyla@beta.example');
  later(s, 8 * DAY);
  await s.A.e.passBlocks();
  assert.deepEqual(kinds(s.A), ['nigar:text']);
  assert.deepEqual(blocks(s.A), ['leyla@beta.example']);
  // An older removed app loses what it kept to pass on, as it starts.
  const data = s.A.e.vault.data;
  data.outbox.push({ to: aylin, payload: { v: 1, kind: 'seen', id: 'seen-old-0000000', to: nigar, ids: [], at: NOW } },
    { to: nigar, payload: { v: 1, kind: 'read', id: 'read-old-0000000', ids: [], at: NOW } });
  const again = new Engine({ data, save: async () => {} }, s.A.e.net, { clock: () => s.now, ticks: () => s.now });
  assert.deepEqual(again.vault.data.outbox.map((item) => item.payload.kind), ['text']);
});

test('a change waiting to be passed on outlasts what the organization keeps', async () => {
  const s = await two();
  s.retention = 7;
  await s.A.e.syncContacts();
  down(s.A);
  await s.A.e.block(nigar);
  s.add(aylin, 3);
  await s.A.e.syncContacts();
  await s.A.e.passBlocks();
  assert.deepEqual(kinds(s.A), ['aylin:block', 'aylin:blocks']);
  later(s, 30 * DAY);
  await s.A.e.syncContacts();
  assert.deepEqual(kinds(s.A), ['aylin:block', 'aylin:blocks']);
  up(s.A);
  await s.A.e.flushOutbox();
  await s.A2.e.pollOnce();
  assert.deepEqual(blocks(s.A2), [nigar]);
});
