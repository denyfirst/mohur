// What a person typed is theirs until it went: it is shown and saved the
// moment they send it, however long the app waits for an answer to something
// else (F5); it goes in the order it was typed (F13); and one that arrived is
// never shown as not sent (C26). What comes is kept whole, whenever the app
// stops. Real libsignal keys; the server is played by the test
// (testing/world.mjs).
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { Engine, NotSent } from '../src/core/engine.mjs';
import { HttpError, Unreachable } from '../src/core/net.mjs';
import { Vault } from '../src/core/vault.mjs';
import { world, aylin, nigar, names, DAY } from '../testing/world.mjs';

const samir = 'samir@alpha.example';
names[samir] = 'Samir Əliyev';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const offline = () => { throw new Unreachable('connect ECONNREFUSED'); };

async function until(ok, ms = 5000) {
  for (const end = Date.now() + ms; !(await ok()); await sleep(5)) {
    if (Date.now() > end) throw new Error('timed out');
  }
}

// stall has every request at path wait until the test lets it go. asked
// counts them.
function stall(w, path) {
  const base = w.e.net.request;
  const g = { asked: 0 };
  let open;
  const gate = new Promise((r) => { open = r; });
  g.open = () => { w.e.net.request = base; open(); };
  w.e.net.request = async (method, url, opts) => {
    if (new URL(url).pathname === path) {
      g.asked++;
      await gate;
    }
    return base(method, url, opts);
  };
  return g;
}

// talking is a world where Aylin, Nigar and Samir have read their lists, and
// Aylin's app keeps a copy of all it saves, in s.saved.
async function talking() {
  const s = world();
  const S1 = s.add(samir, 1);
  for (const w of [s.A, s.N1, s.N2, S1]) await w.e.syncContacts();
  s.S1 = S1;
  s.saved = [];
  s.A.e.vault.save = async () => { s.saved.push(structuredClone(s.A.e.vault.data)); };
  return s;
}

// again is Aylin's app started from what it last saved.
function again(s) {
  const data = structuredClone(s.saved.at(-1));
  s.A.e = new Engine({ data, save: async () => {} }, s.A.e.net, { appVersion: '0.2.0', clock: () => s.now, ticks: () => s.now });
  return s.A.e;
}

const shown = (s, a) => s.A.conv(a).filter((m) => m.dir === 'out').map((m) => [m.text, m.status]);

test('a message is shown and saved at once, whatever the app waits for, and goes in its turn', { timeout: 30000 }, async () => {
  const s = await talking();
  await s.N1.e.sendText(aylin, 'Are you there?');
  await s.A.e.pollOnce();
  // The network stalls without an error as a read receipt goes.
  const g = stall(s.A, '/api/v1/send');
  const reading = s.A.e.markRead(nigar);
  await until(() => g.asked === 1);
  let drawn = 0;
  s.A.e.on('update', () => { drawn++; });
  const sends = [s.A.e.sendText(nigar, 'Yes.'), s.A.e.sendText(samir, 'Call me.')];
  // Shown before anything else runs.
  assert.deepEqual([shown(s, nigar), shown(s, samir), drawn], [[['Yes.', 'sending']], [['Call me.', 'sending']], 2]);
  await sleep(20);
  const kept = s.saved.at(-1);
  assert.deepEqual([kept.convs[nigar].at(-1).text, kept.convs[samir].at(-1).text], ['Yes.', 'Call me.']);
  assert.deepEqual(kept.outbox.filter((i) => i.payload.kind === 'text').map((i) => [i.to, i.payload.text]), [[nigar, 'Yes.'], [samir, 'Call me.']]);
  assert.equal(g.asked, 1, 'nothing goes before its turn');
  g.open();
  await reading;
  const ids = await Promise.all(sends);
  assert.deepEqual([shown(s, nigar), shown(s, samir), s.A.e.vault.data.outbox], [[['Yes.', 'sent']], [['Call me.', 'sent']], []]);
  assert.equal(s.A.conv(nigar).at(-1).id, ids[0]);
  await s.N1.e.pollOnce();
  await s.S1.e.pollOnce();
  assert.deepEqual([s.N1.texts(aylin).at(-1), s.S1.texts(aylin)], ['in: Yes.', ['in: Call me.']]);
});

test('messages typed while the network stalls go when the app starts again, once each and in order', { timeout: 30000 }, async (t) => {
  const was = Engine.STOP_WAIT;
  Engine.STOP_WAIT = 200;
  t.after(() => { Engine.STOP_WAIT = was; });
  const s = await talking();
  const g = stall(s.A, '/api/v1/send');
  for (const text of ['Bir.', 'İki.', 'Üç.']) s.A.e.sendText(nigar, text);
  await until(() => g.asked === 1);
  const stopped = s.A.e;
  await stopped.stop();
  // The window closed; the first may have gone, the app cannot tell.
  assert.deepEqual(s.saved.at(-1).outbox.map((i) => i.payload.text), ['Bir.', 'İki.', 'Üç.']);
  const net = s.A.e.net;
  const request = net.request;
  net.request = offline;
  const e = again(s);
  await e.start();
  assert.deepEqual(shown(s, nigar), [['Bir.', 'waiting'], ['İki.', 'waiting'], ['Üç.', 'waiting']]);
  await e.stop();
  net.request = request;
  // The first was on its way and arrives after all; the app that stopped
  // begins none of the others.
  g.open();
  await sleep(50);
  assert.equal(s.A.sends.length, 1);
  // It holds back what was in its queue then, not what is written later, as
  // by one that joins again.
  await stopped.sendText(samir, 'Later.');
  assert.equal(s.A.sends.length, 2);
  await e.flushOutbox();
  await s.N1.e.pollOnce();
  assert.deepEqual([s.N1.texts(aylin), e.vault.data.outbox], [['in: Bir.', 'in: İki.', 'in: Üç.'], []]);
});

test('an app that quits saves what was just typed first, however long the disk takes', { timeout: 30000 }, async (t) => {
  const was = Engine.STOP_WAIT;
  Engine.STOP_WAIT = 50;
  t.after(() => { Engine.STOP_WAIT = was; });
  const s = await talking();
  let write;
  const disk = new Promise((r) => { write = r; });
  s.A.e.vault.save = () => disk.then(() => { s.saved.push(structuredClone(s.A.e.vault.data)); });
  s.A.e.sendText(nigar, 'Just before I go.');
  let stopped = false;
  const stopping = s.A.e.stop().then(() => { stopped = true; });
  await sleep(300);
  assert.equal(stopped, false, 'the app quit before the message was saved');
  write();
  await stopping;
  assert.equal(s.saved[0].outbox[0].payload.text, 'Just before I go.');
});

test('a message this computer cannot save is taken back and goes nowhere, whatever else is sent meanwhile', { timeout: 30000 }, async () => {
  const s = await talking();
  s.A.refuse = offline;
  await s.A.e.sendText(samir, 'Earlier.');
  s.A.refuse = () => {};
  let fail;
  const save = s.A.e.vault.save;
  s.A.e.vault.save = () => new Promise((_, no) => { fail = () => no(new Error('ENOSPC: no space left on device, write')); });
  s.now += DAY;
  // A pass over the outbox comes to it before the disk answered.
  const flushed = s.A.e.flushOutbox();
  const sending = s.A.e.sendText(nigar, 'No room.');
  sending.catch(() => {});
  s.A.e.vault.save = save;
  await sleep(50);
  assert.deepEqual(shown(s, samir), [['Earlier.', 'sent']]);
  assert.deepEqual([shown(s, nigar), s.A.sends.filter((x) => x.to.includes('nigar.1')).length], [[['No room.', 'sending']], 0]);
  fail();
  await assert.rejects(sending, (e) => !(e instanceof NotSent) && e.message === 'This computer could not save your message, so it was not sent. Check that its disk has room, and send it again.' && /ENOSPC/.test(e.cause.message));
  await flushed;
  assert.deepEqual([shown(s, nigar), shown(s, samir), s.A.e.vault.data.outbox], [[], [['Earlier.', 'sent']], []]);
  assert.equal(s.A.sends.filter((x) => x.to.includes('nigar.1')).length, 0);
  // With room again, it goes.
  await s.A.e.sendText(nigar, 'No room.');
  assert.deepEqual(shown(s, nigar), [['No room.', 'sent']]);
});

test('a pass that comes to a message before its turn sends it, and its turn sends nothing more', { timeout: 30000 }, async () => {
  const s = await talking();
  const g = stall(s.A, '/api/v1/contacts');
  const holding = s.A.e.serial(() => s.A.e.net.request('GET', 'https://x/api/v1/contacts'));
  const pass = s.A.e.flushOutbox();
  const id = s.A.e.sendText(nigar, 'Once.');
  g.open();
  await holding;
  await pass;
  assert.deepEqual(shown(s, nigar), [['Once.', 'sent']]);
  assert.equal(s.A.conv(nigar)[0].id, await id);
  assert.equal(s.A.sends.length, 1);

  // Refused by the pass, it says why, as at its own turn.
  s.A.refuse = () => { throw new HttpError(403, 'Refused by the server.'); };
  const first = s.A.e.flushOutbox();
  const no = s.A.e.sendText(nigar, 'Refused.');
  await assert.rejects(no, (e) => e instanceof NotSent && e.message === 'Refused by the server.');
  await first;
  assert.equal(s.A.sends.length, 2);

  // Blocked before its turn, it goes nowhere.
  s.A.refuse = () => {};
  const blocking = s.A.e.block(nigar);
  await assert.rejects(s.A.e.sendText(nigar, 'Too late.'), (e) => e instanceof NotSent && /^You blocked this person before this was sent\.$/.test(e.message));
  await blocking;
  assert.equal(s.A.sends.length, 2);
  await s.A.e.unblock(nigar);

  // And an app that joins again before its turn takes it along, not sent.
  s.A.e.vault.data.unknown = { text: 'Not known.', at: s.now };
  const joining = s.A.e.joinAgain();
  await s.A.e.sendText(nigar, 'As it joined again.');
  await joining;
  assert.equal(s.A.sends.length, 2);
  assert.equal(s.A.e.vault.data.kept.convs[nigar].at(-1).text, 'As it joined again.');
  await assert.rejects(s.A.e.sendText(nigar, 'Now.'), /^Error: This app is joining again\.$/);
});

// F13: the network was away for a moment, and what was written once it was
// back went before what still waited.
test('a new message goes behind the older ones that wait for the same person', { timeout: 30000 }, async () => {
  const s = await talking();
  s.A.refuse = offline;
  await s.A.e.sendText(nigar, 'Meet at 5.');
  await s.A.e.sendText(samir, 'Salam.');
  s.A.refuse = () => {};
  await s.A.e.sendText(nigar, 'No, at 6.');
  await s.N1.e.pollOnce();
  assert.deepEqual(s.N1.texts(aylin), ['in: Meet at 5.', 'in: No, at 6.']);
  assert.deepEqual([shown(s, nigar), s.A.e.vault.data.outbox.map((i) => i.to)], [[['Meet at 5.', 'sent'], ['No, at 6.', 'sent']], [samir]]);

  // While the older one waits so does the new one, which is not tried by
  // itself, and the pace begins at five seconds again.
  let busy = true;
  s.A.refuse = () => { if (busy) throw new HttpError(503, 'Busy.'); };
  await s.A.e.sendText(nigar, 'Bir.');
  for (let i = 0; i < 9; i++) { s.now += 10 * 60000; await s.A.e.flushOutbox(); }
  const before = s.A.sends.length;
  await s.A.e.sendText(nigar, 'İki.');
  assert.equal(s.A.sends.length - before, 1);
  assert.deepEqual(shown(s, nigar).slice(-2), [['Bir.', 'waiting'], ['İki.', 'waiting']]);
  busy = false;
  s.now += 4999;
  await s.A.e.flushOutbox();
  assert.equal(shown(s, nigar).at(-1)[1], 'waiting');
  s.now += 1;
  await s.A.e.flushOutbox();
  await s.N1.e.pollOnce();
  assert.deepEqual(s.N1.texts(aylin).slice(-2), ['in: Bir.', 'in: İki.']);

  // One the server refuses is left behind, with why, and the new one goes.
  s.A.refuse = offline;
  await s.A.e.sendText(nigar, 'Refused.');
  let n = 0;
  s.A.refuse = () => { if (n++ === 0) throw new HttpError(403, 'Not this one.'); };
  await s.A.e.sendText(nigar, 'After it.');
  assert.deepEqual([shown(s, nigar).slice(-2), s.A.conv(nigar).at(-2).reason], [[['Refused.', 'failed'], ['After it.', 'sent']], 'Not this one.']);
});

test('a receipt waits behind no message, so the other side hears that theirs arrived', { timeout: 30000 }, async () => {
  const s = await talking();
  let no = true;
  s.A.refuse = () => { if (no) throw new HttpError(503, 'Busy.'); };
  await s.A.e.sendText(nigar, 'Waits.');
  await s.N1.e.sendText(aylin, 'Salam.');
  no = false;
  // The pass comes in five seconds; the receipt goes now.
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.e.vault.data.outbox.map((i) => i.payload.kind), ['text']);
  await s.N1.e.pollOnce();
  assert.deepEqual(s.N1.conv(aylin).map((m) => [m.text, m.status]), [['Salam.', 'delivered']]);
});

// C26: the answer to a file's message was lost, its receipts came first, and
// the server refused the second try, as the file was gone from there.
test('a message its receipts showed arrived is never shown as not sent', { timeout: 30000 }, async () => {
  const s = await talking();
  const data = Buffer.from('the contract');
  const gone = () => { throw new HttpError(400, 'An attached file is missing. Send it again.'); };
  // The message goes, and its answer does not come.
  const lose = () => {
    const base = s.A.e.net.request;
    s.A.e.net.request = async (method, url, opts) => {
      const r = await base(method, url, opts);
      if (new URL(url).pathname !== '/api/v1/send') return r;
      s.A.e.net.request = base;
      throw new Unreachable('socket hang up');
    };
  };
  const status = () => { const m = s.A.conv(nigar).at(-1); return [m.status, m.reason]; };
  // Tried again by a pass.
  lose();
  await s.A.e.sendFile(nigar, { name: 'contract.pdf', type: '', data });
  assert.deepEqual(status(), ['waiting', undefined]);
  await s.N1.e.pollOnce();
  await s.N1.e.markRead(aylin);
  await s.A.e.pollOnce();
  assert.equal(status()[0], 'read');
  s.A.refuse = gone;
  s.now += DAY;
  await s.A.e.flushOutbox();
  assert.deepEqual([status(), s.A.e.vault.data.outbox], [['read', undefined], []]);
  assert.ok(s.A.logged.includes('not sent: An attached file is missing. Send it again.'));

  // Tried again at its own turn, after a pass had tried it.
  s.A.refuse = () => {};
  lose();
  const pass = s.A.e.flushOutbox();
  const sending = s.A.e.sendText(nigar, 'Did it come?');
  const arriving = s.A.e.serial(async () => {});
  await pass;
  const m = s.A.e.vault.data.convs[nigar].at(-1);
  assert.equal(m.status, 'sending');
  m.status = 'delivered';
  s.A.refuse = gone;
  await sending;
  await arriving;
  assert.deepEqual([status(), s.A.e.vault.data.outbox], [['delivered', undefined], []]);
});

// ── A save at any moment ──
//
// A message typed is saved while others come. libsignal opens a message once:
// a save that saw its keys moved on, but not what it said, would lose it for
// good if the app stopped right then.

// onDisk gives Aylin's app a vault in a file. Each time her app stores a
// session, the vault is saved as if something were typed just then, and what
// the file holds after that save is kept: a stop at that moment leaves it.
async function onDisk(t, s) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-typed-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const key = crypto.randomBytes(32);
  const file = path.join(dir, 'vault.bin');
  const vault = await Vault.open(file, async () => key);
  vault.data = s.A.e.vault.data;
  await vault.save();
  s.A.e.vault = vault;
  const stops = [];
  const { sessions } = s.A.e;
  const store = sessions.saveSession.bind(sessions);
  sessions.saveSession = async (a, record) => {
    await store(a, record);
    stops.push(vault.save().then(() => fs.readFileSync(file)));
    // Long enough for the save to run now, if nothing holds it.
    await sleep(30);
  };
  // left is what the vault held at each of those moments.
  const left = async () => {
    const out = [];
    for (const bytes of await Promise.all(stops)) {
      const f = path.join(dir, `stop-${out.length}.bin`);
      fs.writeFileSync(f, bytes);
      out.push((await Vault.open(f, async () => key)).data);
    }
    return out;
  };
  return { left, restore: () => { sessions.saveSession = store; } };
}

// carriesOn starts Aylin's app from data, gives it the batch again, as a
// server does that heard no acknowledgement, and returns what she sees.
async function carriesOn(s, data, batch) {
  s.A.e = new Engine({ data, save: async () => {} }, s.A.e.net, { appVersion: '0.2.0', clock: () => s.now, ticks: () => s.now });
  s.box[`${aylin}.1`].push(...structuredClone(batch));
  await s.A.e.syncContacts();
  await s.A.e.pollOnce();
  await s.A.e.flushOutbox();
  return s.A.texts(nigar);
}

test('a stop at any moment while messages open loses none, and no receipt', { timeout: 60000 }, async (t) => {
  const s = await talking();
  const texts = ['Bir.', 'İki.', 'Üç.'];
  for (const text of texts) await s.N1.e.sendText(aylin, text);
  const batch = structuredClone(s.box[`${aylin}.1`]);
  const disk = await onDisk(t, s);
  await s.A.e.pollOnce();
  disk.restore();
  const moments = await disk.left();
  assert.ok(moments.length >= 3, `${moments.length} moments`);
  for (const [i, data] of moments.entries()) {
    s.box[`${nigar}.1`].length = 0;
    const receipts = new Set();
    const kept = structuredClone(data);
    assert.deepEqual(await carriesOn(s, kept, batch), texts.map((x) => `in: ${x}`), `moment ${i}`);
    // Each message has its receipt, by its id, and none has two.
    const ids = s.A.e.vault.data.convs[nigar].filter((m) => m.dir === 'in').map((m) => m.id);
    const back = structuredClone(s.N1.e.vault.data);
    await s.N1.e.pollOnce();
    for (const m of s.N1.e.vault.data.convs[aylin]) if (m.status === 'delivered') receipts.add(m.id);
    assert.deepEqual([...receipts].sort(), [...ids].sort(), `receipts, moment ${i}`);
    s.N1.e.vault.data = back;
  }
});

test('a stop at any moment while messages that waited open loses none', { timeout: 60000 }, async (t) => {
  const s = await talking();
  const texts = ['Bir.', 'İki.', 'Üç.'];
  for (const text of texts) await s.N1.e.sendText(aylin, text);
  // They came before their sender could be checked.
  const batch = s.box[`${aylin}.1`].splice(0);
  s.A.e.vault.data.waiting = batch.map((env) => ({ env, size: 1000, arrived: s.now, received: s.now }));
  const disk = await onDisk(t, s);
  await s.A.e.syncContacts();
  disk.restore();
  assert.deepEqual(s.A.texts(nigar), texts.map((x) => `in: ${x}`));
  const moments = await disk.left();
  assert.ok(moments.length >= 3, `${moments.length} moments`);
  // They were acknowledged long ago, so no server sends them again.
  for (const [i, data] of moments.entries()) assert.deepEqual(await carriesOn(s, data, []), texts.map((x) => `in: ${x}`), `moment ${i}`);
});
