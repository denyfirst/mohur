// Deleting a message for oneself: it goes from all of the person's computers,
// the other person keeps theirs and hears nothing, and it does not come back.
// Every device here is an app with real libsignal keys.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { HttpError, Unreachable } from '../src/core/net.mjs';
import { aylin, nigar, DAY, MIN, world } from '../testing/world.mjs';

const NOW = Date.UTC(2027, 0, 2, 9);
const kamran = 'kamran@alpha.example';

const down = (w) => { w.refuse = () => { throw new Unreachable('connect ECONNREFUSED'); }; };
const up = (w) => { w.refuse = () => {}; };
const later = (s, ms) => { s.now += ms; s.date = s.now; };
// again has the network back, and sends what waits once it is its time.
async function again(s, w) {
  up(w);
  later(s, 11 * MIN);
  await w.e.flushOutbox();
}
const idOf = (w, whom, text) => w.conv(whom).find((m) => m.text === text || m.file?.name === text).id;
const kinds = (w) => w.e.vault.data.outbox.map((item) => `${item.to.split('@')[0]}:${item.payload.kind}`);
// gone deletes what says text, and waits until the others were told.
async function gone(w, whom, text, mine) {
  const was = await w.e.deleteForMe(whom, idOf(w, whom, text), mine);
  await w.e.queue;
  return was;
}

// two is Aylin with two computers and Nigar with two, each with two messages
// from either side.
async function two() {
  const s = world(NOW);
  s.date = NOW;
  s.A2 = s.add(aylin, 2);
  s.all = [s.A, s.A2, s.N1, s.N2];
  s.poll = async () => { for (const w of s.all) await w.e.pollOnce(); };
  for (const w of s.all) await w.e.syncContacts();
  for (const [w, to, text] of [[s.A, nigar, 'Mine, one.'], [s.N1, aylin, 'Hers, one.'], [s.A, nigar, 'Mine, two.'], [s.N1, aylin, 'Hers, two.']]) {
    await w.e.sendText(to, text);
    await s.poll();
  }
  await s.poll();
  return s;
}

test('a message deleted for oneself goes from all of one\'s computers, and the other person keeps it and hears nothing', async () => {
  const s = await two();
  assert.deepEqual(s.A2.texts(nigar), ['out: Mine, one.', 'in: Hers, one.', 'out: Mine, two.', 'in: Hers, two.']);
  const n = s.A.sends.length;
  assert.equal(await gone(s.A, nigar, 'Hers, one.', false), true);
  assert.equal(await gone(s.A, nigar, 'Mine, two.', true), true);
  await s.poll();
  for (const w of [s.A, s.A2]) assert.deepEqual(w.texts(nigar), ['out: Mine, one.', 'in: Hers, two.']);
  for (const w of [s.N1, s.N2]) assert.deepEqual(w.texts(aylin), ['in: Mine, one.', 'out: Hers, one.', 'in: Mine, two.', 'out: Hers, two.']);
  // Each went to Aylin's other computer alone, and nothing waits.
  assert.deepEqual(s.A.sends.slice(n).map((x) => x.to), [['aylin.2'], ['aylin.2']]);
  assert.deepEqual(kinds(s.A), []);

  // The second computer deletes the rest: with nothing left the conversation goes.
  await gone(s.A2, nigar, 'Mine, one.', true);
  await gone(s.A2, nigar, 'Hers, two.', false);
  await s.poll();
  for (const w of [s.A, s.A2]) assert.equal(Object.hasOwn(w.e.vault.data.convs, nigar), false);
  // What is kept says which messages they were, and nothing of what they said.
  const kept = JSON.stringify(s.A.e.vault.data);
  for (const words of ['Mine, one.', 'Hers, one.', 'Mine, two.', 'Hers, two.']) assert.ok(!kept.includes(words), words);
  // Writing goes on as before.
  await s.N1.e.sendText(aylin, 'Hers, three.');
  await s.poll();
  assert.deepEqual(s.A.texts(nigar), ['in: Hers, three.']);
});

test('deleting does not wait for the network, and its word goes once there is one', async () => {
  const s = await two();
  let answer;
  const request = s.A.e.net.request;
  s.A.e.net.request = (method, url, opts) => (new URL(url).pathname === '/api/v1/send' ? new Promise((_, no) => { answer = () => no(new Unreachable('timed out')); }) : request(method, url, opts));
  const stalled = s.A.e.sendText(nigar, 'Stalls.');
  while (!answer) await new Promise((r) => { setTimeout(r, 1); });
  // The queue is held by what stalls.
  assert.equal(await s.A.e.deleteForMe(nigar, idOf(s.A, nigar, 'Hers, one.'), false), true);
  assert.ok(!s.A.texts(nigar).includes('in: Hers, one.'));
  assert.deepEqual(kinds(s.A), ['nigar:text', 'aylin:delete'], 'the word is kept with the deleting');
  answer();
  await stalled;
  down(s.A);
  s.A.e.net.request = request;
  await s.A.e.queue;
  assert.deepEqual(kinds(s.A), ['nigar:text', 'aylin:delete']);
  await again(s, s.A);
  await s.poll();
  assert.ok(!s.A2.texts(nigar).includes('in: Hers, one.'));
});

test('a message that waits to be sent goes no more once it is deleted', async () => {
  const s = await two();
  down(s.A);
  await s.A.e.sendText(nigar, 'Sent to the wrong one.');
  await s.A.e.sendText(nigar, 'This one goes.');
  assert.equal(s.A.conv(nigar).at(-1).status, 'waiting');
  await gone(s.A, nigar, 'Sent to the wrong one.', true);
  assert.deepEqual(kinds(s.A).sort(), ['aylin:delete', 'nigar:text']);
  await again(s, s.A);
  await s.poll();
  assert.deepEqual(s.N1.texts(aylin).slice(4), ['in: This one goes.']);
  assert.deepEqual(s.A2.texts(nigar).slice(4), ['out: This one goes.']);
  // One that was refused is deleted as any other.
  s.A.refuse = () => { throw new HttpError(403, 'Not allowed.'); };
  await assert.rejects(s.A.e.sendText(nigar, 'Refused.'), /Not allowed/);
  up(s.A);
  assert.equal(await gone(s.A, nigar, 'Refused.', true), true);
  assert.deepEqual(s.A.texts(nigar).at(-1), 'out: This one goes.');
});

// stalls holds the first request of w whose path starts with what is given,
// until go lets it run or fails it.
async function stalls(w, start) {
  const { request } = w.e.net;
  let arrived;
  const there = new Promise((r) => { arrived = r; });
  let go;
  const held = new Promise((r) => { go = r; });
  w.e.net.request = async (method, url, opts) => {
    if (!new URL(url).pathname.startsWith(start)) return request(method, url, opts);
    w.e.net.request = request;
    arrived();
    const e = await held;
    if (e) throw e;
    return request(method, url, opts);
  };
  return { there, go };
}

test('a message deleted while it is being sent is not tried again, and goes from everywhere if it went', async () => {
  for (const [path, e, went] of [['/api/v1/send', new Unreachable('timed out'), false], ['/api/v1/send', new HttpError(409, 'Read the list again.', {}), false],
    // It waits for the keys of a new computer: nothing has gone yet.
    ['/api/v1/keys', null, false], ['/api/v1/send', null, true]]) {
    const s = await two();
    if (path === '/api/v1/keys') { s.add(nigar, 3); await s.A.e.syncContacts(); }
    const { there, go } = await stalls(s.A, path);
    const turn = s.A.e.sendText(nigar, 'In hand.');
    await there;
    assert.equal(s.A.conv(nigar).at(-1).status, 'sending');
    assert.equal(await s.A.e.deleteForMe(nigar, idOf(s.A, nigar, 'In hand.'), true), true);
    go(e);
    await turn;
    await s.A.e.queue;
    await again(s, s.A);
    await s.poll();
    const what = `${path} ${e ? e.message : 'goes on'}`;
    assert.deepEqual(kinds(s.A), [], what);
    for (const w of [s.A, s.A2]) assert.ok(!w.texts(nigar).includes('out: In hand.'), what);
    for (const w of [s.N1, s.N2]) assert.equal(w.texts(aylin).includes('in: In hand.'), went, what);
  }
});

test('the word of a deleting outlasts what the organization keeps', async () => {
  const s = await two();
  s.retention = 7;
  for (const w of [s.A, s.A2]) await w.e.syncContacts();
  await s.N1.e.sendText(aylin, 'Waits for the second.');
  await s.A.e.pollOnce();
  down(s.A);
  await gone(s.A, nigar, 'Waits for the second.', false);
  later(s, 8 * DAY);
  await tidied(s.A);
  assert.deepEqual(kinds(s.A).filter((k) => k.startsWith('aylin')), ['aylin:delete']);
  await again(s, s.A);
  // The second computer was off all the time, and gets both at once.
  await s.A2.e.pollOnce();
  assert.ok(!s.A2.texts(nigar).includes('in: Waits for the second.'));
});

test('a message deleted comes back from no one who sends it again, for as long as it can come', async () => {
  const s = await two();
  // Nigar's app gets no answer for what arrived, and sends it again.
  const request = s.N1.e.net.request;
  s.N1.e.net.request = async (method, url, opts) => {
    const got = await request(method, url, opts);
    if (new URL(url).pathname === '/api/v1/send') throw new Unreachable('connection lost');
    return got;
  };
  await s.N1.e.sendText(aylin, 'Once only.');
  await s.A.e.pollOnce();
  await gone(s.A, nigar, 'Once only.', false);
  s.N1.e.net.request = request;
  const sent = s.A.sends.length;
  await s.N1.e.flushOutbox();
  await s.poll();
  for (const w of [s.A, s.A2]) assert.ok(!w.texts(nigar).includes('in: Once only.'));
  assert.equal(s.A.sends.length, sent, 'no receipt for what is not kept');

  // Which message it was is kept 31 days and no longer. A computer's clock
  // that jumps ahead alone ends nothing.
  s.A.now = s.now + 60 * DAY;
  await s.A.e.syncContacts();
  await tidied(s.A);
  assert.equal(s.A.e.vault.data.deleted.length, 1);
  delete s.A.now;
  later(s, 31 * DAY);
  await s.A.e.syncContacts();
  await s.A.e.markRead(nigar);
  assert.equal(s.A.e.vault.data.deleted.length, 1);
  await tidied(s.A);
  assert.equal(s.A.e.vault.data.deleted.length, 1);
  later(s, 1);
  await s.A.e.syncContacts();
  await tidied(s.A);
  assert.equal(s.A.e.vault.data.deleted, undefined);
});

// tidied runs what the app does every ten minutes: a start does it first.
async function tidied(w) {
  await w.e.start();
  await w.e.stop();
}

test('on a computer that hears of the deleting first, the message is not kept when it comes', async () => {
  const s = await two();
  await s.N1.e.sendText(aylin, 'Late on the other.');
  await s.A.e.sendText(nigar, 'Mine, late too.');
  await s.A.e.pollOnce();
  // What is for the second computer stays on its way.
  const box = s.box[`${aylin}.2`];
  const held = box.splice(0);
  await gone(s.A, nigar, 'Late on the other.', false);
  await gone(s.A, nigar, 'Mine, late too.', true);
  await s.A2.e.pollOnce();
  const before = s.A2.texts(nigar);
  box.push(...held);
  const sent = s.A2.sends.length;
  await s.A2.e.pollOnce();
  assert.deepEqual(s.A2.texts(nigar), before);
  assert.equal(s.A2.sends.length, sent, 'it sends no receipt for it');
  assert.deepEqual(s.A2.logged.filter((line) => line.includes('could not be opened')), []);
});

test('nobody else deletes anything here: not the other person, not a removed computer, and no word that does not read', async () => {
  const s = await two();
  const all = s.A.texts(nigar);
  const at = s.now;
  const word = { v: 1, kind: 'delete', id: 'delete-word-00000', to: nigar, of: idOf(s.A, nigar, 'Hers, one.'), mine: false, at };
  // The other person asks, naming either of them.
  for (const to of [nigar, aylin]) await s.N1.raw(aylin, 1, { ...word, to });
  // One's own other computer says what does not read.
  const own = idOf(s.A, nigar, 'Mine, one.');
  const odd = [{ of: undefined }, { of: 'short' }, { of: 7 }, { of: [word.of] }, { of: 'x'.repeat(65) }, { mine: undefined }, { mine: 'no' }, { mine: 1 },
    { to: undefined }, { to: aylin }, { to: 'not an address' }, { to: '__proto__' }, { id: 'x' }, { v: 2 }];
  // The right message of the wrong side, and of no conversation here.
  const wrong = [{ mine: true }, { of: own, mine: false }, { to: kamran }];
  for (const o of odd) await s.A2.raw(aylin, 1, { ...word, ...o });
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), all);
  assert.equal(s.A.e.vault.data.deleted, undefined, 'nothing is noted');
  for (const o of wrong) await s.A2.raw(aylin, 1, { ...word, ...o });
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), all);
  assert.deepEqual(s.A.e.snapshot().convs[aylin], undefined);

  // A computer that was removed may be a stolen one.
  s.listed[aylin] = [1];
  await s.A.e.syncContacts();
  await s.A2.raw(aylin, 1, word);
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), all);
  assert.ok(!(s.A.e.vault.data.deleted || []).some((g) => g.with === nigar && g.id === word.of && g.dir === 'in'), 'nor is it noted for later');
});

test('of two messages with one id, only the one asked for goes', async () => {
  const s = await two();
  // The other side chooses its ids, and knows those of what it got.
  const id = idOf(s.A, nigar, 'Mine, one.');
  await s.N1.raw(aylin, 1, { v: 1, kind: 'text', id, text: 'The same id.', at: s.now });
  await s.A.e.pollOnce();
  assert.equal(await s.A.e.deleteForMe(nigar, id, false), true);
  assert.deepEqual(s.A.texts(nigar), ['out: Mine, one.', 'in: Hers, one.', 'out: Mine, two.', 'in: Hers, two.']);
  assert.equal(await s.A.e.deleteForMe(nigar, id, false), false);
  assert.equal(await s.A.e.deleteForMe(nigar, id, true), true);
  assert.deepEqual(s.A.texts(nigar), ['in: Hers, one.', 'out: Mine, two.', 'in: Hers, two.']);

  // Nor does one that comes later with the id of one that was deleted.
  const hers = idOf(s.A, nigar, 'Hers, one.');
  await s.A.e.deleteForMe(nigar, hers, false);
  await s.A2.raw(aylin, 1, { v: 1, kind: 'text', id: hers, text: 'Mine, same id.', at: s.now, to: nigar });
  const K = s.add(kamran, 1);
  await K.e.syncContacts();
  await K.raw(aylin, 1, { v: 1, kind: 'text', id: hers, text: 'His, same id.', at: s.now });
  await s.N1.raw(aylin, 1, { v: 1, kind: 'text', id: hers, text: 'Hers again.', at: s.now });
  await s.A.e.pollOnce();
  assert.deepEqual([s.A.texts(nigar).at(-1), s.A.texts(kamran)], ['out: Mine, same id.', ['in: His, same id.']]);
});

test('the word goes to the others once it is saved, and after a stop with the next start', async (t) => {
  const s = await two();
  const { e } = s.A;
  const sent = s.A.sends.length;
  const gate = () => { let open; const shut = new Promise((r) => { open = r; }); return { open, shut }; };
  // What sends all that waits runs while the word is being saved.
  const { save } = e.vault;
  const [busy, disk] = [gate(), gate()];
  e.serial(() => busy.shut);
  const flush = e.flushOutbox();
  e.vault.save = async () => { await disk.shut; return save(); };
  const turn = e.deleteForMe(nigar, idOf(s.A, nigar, 'Hers, one.'), false);
  busy.open();
  await flush;
  assert.deepEqual([s.A.sends.length, kinds(s.A)], [sent, ['aylin:delete']]);
  disk.open();
  await turn;
  await e.queue;
  assert.deepEqual([s.A.sends.length, kinds(s.A)], [sent + 1, []]);

  // An app that stops does not wait for ever for what stalls before it.
  const wait = Engine.STOP_WAIT;
  t.after(() => { Engine.STOP_WAIT = wait; });
  Engine.STOP_WAIT = 20;
  const stalled = gate();
  e.serial(() => stalled.shut);
  await e.deleteForMe(nigar, idOf(s.A, nigar, 'Mine, one.'), true);
  await e.stop();
  stalled.open();
  await e.queue;
  assert.deepEqual([s.A.sends.length, kinds(s.A)], [sent + 1, ['aylin:delete']]);
  await e.flushOutbox();
  await s.A2.e.pollOnce();
  assert.deepEqual(s.A2.texts(nigar), ['out: Mine, two.', 'in: Hers, two.']);
});

test('a clock that was ahead keeps what was deleted no longer than it should', async () => {
  const s = await two();
  await gone(s.A, nigar, 'Hers, one.', false);
  s.A.e.vault.data.deleted[0].at = s.now + 400 * DAY;
  await tidied(s.A);
  later(s, 31 * DAY + 1);
  await s.A.e.syncContacts();
  await tidied(s.A);
  assert.equal(s.A.e.vault.data.deleted, undefined);
});

test('what is not there, or is no message, is not deleted, and no one is told', async () => {
  const s = await two();
  const sent = s.A.sends.length;
  const data = s.A.e.vault.data;
  data.convs[nigar].push({ id: 'N'.repeat(22), dir: 'system', kind: 'notice', text: 'Nigar added a device.', at: s.now, received: s.now });
  for (const mine of [true, false]) {
    assert.equal(await s.A.e.deleteForMe(nigar, 'N'.repeat(22), mine), false);
    assert.equal(await s.A.e.deleteForMe(nigar, 'Z'.repeat(22), mine), false);
    assert.equal(await s.A.e.deleteForMe('kamran@beta.example', 'Z'.repeat(22), mine), false);
  }
  for (const to of [aylin, 'nobody', '__proto__', undefined, 7]) await assert.rejects(s.A.e.deleteForMe(to, 'Z'.repeat(22), true));
  await s.A.e.queue;
  assert.deepEqual([s.A.sends.length, s.A.conv(nigar).length, data.deleted], [sent, 5, undefined]);
});

test('the kept copy of a sent file goes with its message, and a file that comes down is not given', async (t) => {
  const s = await two();
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-deleting-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  s.A.e.vault.file = path.join(dir, 'vault.bin');
  const copies = () => fs.readdirSync(path.join(dir, 'sent')).sort();
  const first = await s.A.e.sendFile(nigar, { name: 'salaries.pdf', type: '', data: Buffer.from('not for her') });
  const second = await s.A.e.sendFile(nigar, { name: 'offer.pdf', type: '', data: Buffer.from('for her') });
  await s.poll();
  assert.deepEqual(copies(), [first, second].sort());
  await gone(s.A, nigar, 'salaries.pdf', true);
  assert.deepEqual(copies(), [second]);
  assert.equal((await s.A.e.openFile(nigar, second)).data.toString(), 'for her');
  await assert.rejects(s.A.e.openFile(nigar, first), /not in this conversation/);
  await s.poll();
  assert.ok(!s.A2.texts(nigar).includes('out: salaries.pdf'));
  // Nigar keeps her file.
  assert.ok(s.N1.texts(aylin).includes('in: salaries.pdf'));
});

test('deleting an unread message makes it read by no one', async () => {
  const s = await two();
  const unread = (w) => w.e.snapshot().people.find((p) => p.address === nigar).unread;
  assert.deepEqual([unread(s.A), unread(s.A2)], [2, 2]);
  await gone(s.A, nigar, 'Hers, one.', false);
  await s.A2.e.pollOnce();
  assert.deepEqual([unread(s.A), unread(s.A2)], [1, 1]);
  await s.A.e.markRead(nigar);
  await s.poll();
  assert.deepEqual(s.N1.conv(aylin).filter((m) => m.dir === 'out').map((m) => m.status), ['delivered', 'read']);
});

test('a computer that cannot save says so, and deletes it with the next save', async () => {
  const s = await two();
  const { save } = s.A.e.vault;
  let saved = '';
  s.A.e.vault.save = async () => { throw new Error('ENOSPC'); };
  await assert.rejects(s.A.e.deleteForMe(nigar, idOf(s.A, nigar, 'Hers, one.'), false), /could not save that/);
  s.A.e.vault.save = async () => { saved = JSON.stringify(s.A.e.vault.data); return save(); };
  await s.A.e.markRead(nigar);
  assert.ok(saved.includes('Hers, two.') && !saved.includes('Hers, one.'));
  await s.A.e.flushOutbox();
  await s.A2.e.pollOnce();
  assert.ok(!s.A2.texts(nigar).includes('in: Hers, one.'));
});

test('a removed app deletes what it kept, and tells no one', async () => {
  const s = await two();
  s.A.e.token = null;
  const request = s.A.e.net.request;
  s.A.e.net.request = async (method, url, opts) => {
    if (new URL(url).pathname === '/api/v1/session') throw new HttpError(410, 'This computer was removed from your Mohur account.', { error: 'removed' });
    return request(method, url, opts);
  };
  await assert.rejects(s.A.e.signIn(), (e) => e.status === 410);
  const sent = s.A.sends.length;
  await gone(s.A, nigar, 'Hers, one.', false);
  assert.deepEqual([s.A.texts(nigar).length, kinds(s.A), s.A.sends.length], [3, [], sent]);
});

test('no more than 2,000 deleted messages are noted, the last ones', async () => {
  const s = await two();
  const d = s.A.e.vault.data;
  d.deleted = Array.from({ length: 2000 }, (_, i) => ({ with: nigar, dir: 'in', id: String(i).padStart(22, 'D'), at: s.now }));
  const id = idOf(s.A, nigar, 'Hers, one.');
  await gone(s.A, nigar, 'Hers, one.', false);
  assert.equal(d.deleted.length, 2000);
  assert.equal(d.deleted[0].id, String(1).padStart(22, 'D'));
  assert.deepEqual(d.deleted.at(-1), { with: nigar, dir: 'in', id, at: s.now });
});
