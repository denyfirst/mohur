// What a sender, an organization or a partner's server can make this app
// keep, and for how long (S31, S37, S50), and what reaches its log (C139).
import test from 'node:test';
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import * as Signal from '@signalapp/libsignal-client';
import { SHOWN } from '../src/core/engine.mjs';
import { b64, sign, ContextDevice } from '../src/core/proto.mjs';
import { world, alpha, aylin, nigar, names, DAY } from '../testing/world.mjs';

const DROPPED = 'A message could not be opened and was dropped.';
const droppedToday = (n) => `${n} messages could not be opened today and were dropped.`;
const SENDER = 'More messages came from this person today than this computer keeps from one person in a day, so the rest of today\'s were not kept.';
const DOMAIN = 'More messages came from alpha.example today than this computer keeps from one organization in a day, so the rest of today\'s from there were not kept.';
const FULL = 'This computer holds as many messages as it can keep, so this one and those after it were not kept.';
const box = (s) => s.box[`${aylin}.1`];
const newId = () => b64(crypto.randomBytes(16));
const text = (s, t) => ({ v: 1, kind: 'text', id: newId(), text: t, at: s.now });
const made = (o) => Object.keys(o).filter((a) => /^x\d+@/.test(a));

// certified is a device certificate this organization's key signs for an
// address its list never names, as a server can make up without end.
function certified(address) {
  const identity = Signal.PrivateKey.generate();
  const c = { address, name: 'Someone', device: 1, identityKey: b64(identity.getPublicKey().serialize()), authKey: b64(crypto.randomBytes(32)), issued: 1001 };
  return { ...c, sig: sign(alpha.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
}

// someone adds a person to the world, listed or not, under a name; their
// app has read the list, so it can write to Aylin.
async function someone(s, address, listed = true) {
  names[address] = address.split('@')[0];
  const w = s.add(address, 1, listed);
  await w.e.syncContacts();
  return w;
}

async function both() {
  const s = world();
  await s.A.e.syncContacts();
  await s.N1.e.syncContacts();
  return s;
}

// S31: a partner's server can certify as many made-up senders as it likes.
test('made-up senders whose messages do not open leave nothing, and the list is read once for them all', async () => {
  const s = world();
  await s.A.e.syncContacts();
  const reads = s.A.reads;
  for (let i = 0; i < 40; i++) {
    const a = `x${i}@alpha.example`;
    box(s).push({ id: crypto.randomUUID(), from: a, fromDevice: 1, fromCert: certified(a), type: Signal.CiphertextMessageType.Whisper, body: b64(crypto.randomBytes(80)) });
  }
  await s.A.e.pollOnce();
  const d = s.A.e.vault.data;
  assert.deepEqual([s.A.reads - reads, made(d.pins), made(d.convs), made(d.signal.sessions)], [1, [], [], []]);
  assert.equal(s.A.logged.filter((l) => /^a message from x\d+@alpha\.example could not be opened: /.test(l)).length, 40);
});

test('a stranger is kept once something they sent is, and not for a receipt or a message that does not read', async () => {
  const s = world();
  const [X1, X2, X3] = await Promise.all(['x1', 'x2', 'x3'].map((n) => someone(s, `${n}@alpha.example`, false)));
  await s.A.e.syncContacts();
  await X1.raw(aylin, 1, text(s, 'Salam'));
  await X2.raw(aylin, 1, { v: 1, kind: 'receipt', id: newId(), ids: [newId()], at: s.now });
  await X3.sealed(aylin, 1, Buffer.from('Secret plan: meet at noon'));
  await s.A.e.pollOnce();
  const d = s.A.e.vault.data;
  assert.deepEqual([made(d.pins), made(d.convs), made(d.signal.sessions)], [['x1@alpha.example'], ['x1@alpha.example'], ['x1@alpha.example.1']]);
  assert.deepEqual(s.A.texts('x1@alpha.example'), ['in: Salam']);
  // What did not read stays out of the log (C139).
  assert.ok(s.A.logged.includes('a message from x3@alpha.example could not be opened: bad payload'));
  assert.ok(!s.A.logged.some((l) => l.includes('Secret')));
});

test('a stranger the list names by the read their message made stays, whatever their message was', async () => {
  const s = world();
  const [X1, X2] = await Promise.all(['x1', 'x2'].map((n) => someone(s, `${n}@alpha.example`, false)));
  await s.A.e.syncContacts();
  s.listed['x1@alpha.example'] = [1];
  s.listed['x2@alpha.example'] = [1];
  // Each first in a batch of its own, so its message makes the read.
  await X2.raw(aylin, 1, { v: 1, kind: 'receipt', id: newId(), ids: [newId()], at: s.now });
  await s.A.e.pollOnce();
  assert.ok(Object.hasOwn(s.A.e.vault.data.pins, 'x2@alpha.example'), 'a pin the list gave stays, though nothing was kept');
  delete s.listed['x1@alpha.example'];
  await s.A.e.syncContacts();
  s.listed['x1@alpha.example'] = [1];
  await X1.sealed(aylin, 1, Buffer.from('not a message'));
  await s.A.e.pollOnce();
  const d = s.A.e.vault.data;
  assert.deepEqual([made(d.pins).sort(), d.people.map((p) => p.address).sort()], [['x1@alpha.example', 'x2@alpha.example'], [nigar, 'x1@alpha.example', 'x2@alpha.example']]);
  // One whose message did not open has a line; one who sent a receipt, nothing.
  assert.deepEqual([s.A.texts('x1@alpha.example'), s.A.texts('x2@alpha.example')], [[DROPPED], []]);
});

// C139 and S37: only what reads as a message is kept, and nothing it says is logged.
test('a message that does not read is dropped with a line, and says only that in the log', async () => {
  const s = await both();
  await s.N1.sealed(aylin, 1, Buffer.from('Secret plan: meet at noon'));
  await s.N1.sealed(aylin, 1, Buffer.from('["Secret", "list"]'));
  await s.N1.raw(aylin, 1, { v: 1, kind: 'text', id: 'S'.repeat(190000), text: 'Secret id', at: s.now });
  await s.N1.raw(aylin, 1, { v: 1, kind: 'text', id: 'Secret id with spaces', text: 'x', at: s.now });
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), [droppedToday(4)]);
  assert.deepEqual(s.A.logged.filter((l) => l.includes('could not be opened')).map((l) => l.split(': ')[1]), ['bad payload', 'bad payload', 'unknown payload', 'unknown payload']);
  assert.ok(!s.A.logged.some((l) => l.includes('Secret')));
  assert.ok(!JSON.stringify(s.A.e.vault.data).includes('SSSS'), 'the long id is kept nowhere');
});

test('a file is kept only when its blob, key, iv, hash and size read as a file\'s', async () => {
  const s = await both();
  const good = { blob: 'B'.repeat(22), name: 'plan\u0000.pdf', type: 'application/pdf', size: 10,
    key: b64(crypto.randomBytes(32)), iv: b64(crypto.randomBytes(12)), sha256: b64(crypto.randomBytes(32)) };
  const bad = [{ blob: '../../etc' }, { blob: 'B'.repeat(65) }, { key: b64(crypto.randomBytes(31)) }, { key: 'k'.repeat(190000) }, { iv: b64(crypto.randomBytes(16)) },
    { sha256: 'not base64!' }, { size: -1 }, { size: 100 * 1024 * 1024 + 1 }, { size: 2 ** 60 }, { size: '10' }, { size: 1.5 }, { key: undefined }];
  for (const change of [...bad, {}]) {
    const file = { ...good, ...change };
    await s.N1.raw(aylin, 1, { v: 1, kind: 'file', id: newId(), file, at: s.now });
    box(s).at(-1).blobs = [file.blob];
  }
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), [droppedToday(bad.length), 'in: plan.pdf']);
  const kept = s.A.e.vault.data.convs[nigar].at(-1).file;
  assert.deepEqual([kept.name, kept.size, kept.key], ['plan.pdf', 10, good.key]);
});

test('a name longer than Windows takes keeps its extension as it comes, and so its warning (C110)', async () => {
  const s = await both();
  const good = { blob: 'B'.repeat(22), type: '', size: 10, key: b64(crypto.randomBytes(32)), iv: b64(crypto.randomBytes(12)), sha256: b64(crypto.randomBytes(32)) };
  for (const name of ['p'.repeat(400) + '.pdf', '🙂'.repeat(400) + '.js', 'invoice.pdf' + '\u3164'.repeat(400) + '.exe']) {
    await s.N1.raw(aylin, 1, { v: 1, kind: 'file', id: newId(), file: { ...good, name }, at: s.now });
    box(s).at(-1).blobs = [good.blob];
  }
  await s.A.e.pollOnce();
  const kept = s.A.e.vault.data.convs[nigar].map((m) => m.file.name);
  assert.ok(kept.every((n) => n.length <= 255 && n.isWellFormed()));
  const shown = s.A.e.snapshot({ open: nigar }).convs[nigar].map((m) => m.file);
  assert.deepEqual(shown.map((f) => [f.name.slice(-4), f.runs]), [['.pdf', false], ['🙂.js'.slice(-4), true], ['.exe', true]]);
  assert.equal(shown[2].name, 'invoice.pdf.exe');
});

test('text keeps no control characters but tab and line ends, and no lone surrogates, also in a copy from another computer', async () => {
  const s = await both();
  const A2 = s.add(aylin, 2);
  await A2.e.syncContacts();
  await s.A.e.syncContacts();
  await s.N1.raw(aylin, 1, text(s, 'a\u0000b\u001b[31mc\td\ne\r\nf\u007fg\u0085\ud800h😀'));
  await A2.raw(aylin, 1, { v: 1, kind: 'text', id: newId(), to: nigar, text: 'mine\u0007\u2028', at: s.now });
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['in: ab[31mc\td\ne\r\nfg\u0085\ufffdh😀', 'out: mine\u2028']);
});

// S37: what one sender, and one organization, can have kept in a day.
test('one sender has at most 1,000 messages kept a day; the rest are opened, not kept, with one line', { timeout: 120000 }, async () => {
  const s = await both();
  for (let i = 0; i < 1003; i++) await s.N1.raw(aylin, 1, text(s, 'n' + i));
  await s.A.e.pollOnce();
  const conv = s.A.e.vault.data.convs[nigar];
  assert.deepEqual([conv.filter((m) => m.dir === 'in').length, conv.at(999).text, conv.filter((m) => m.dir === 'system').map((m) => m.text)], [1000, 'n999', [SENDER]]);
  assert.equal(s.A.logged.filter((l) => l.startsWith(`messages from ${nigar} are not kept today`)).length, 1);
  // The keys stayed in step: the next day, what comes is kept again.
  s.now += DAY;
  await s.N1.raw(aylin, 1, text(s, 'the next day'));
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in: the next day');
});

test('one sender has at most 4 MiB kept a day, and one organization 16 MiB', { timeout: 120000 }, async () => {
  const s = await both();
  const long = 'ə'.repeat(20000);
  for (let i = 0; i < 106; i++) await s.N1.raw(aylin, 1, text(s, long));
  await s.A.e.pollOnce();
  // 400 bytes and twice the text each: 103 fit in 4 MiB.
  assert.deepEqual([s.A.e.vault.data.convs[nigar].filter((m) => m.dir === 'in').length, s.A.texts(nigar).filter((t) => t === SENDER).length], [103, 1]);

  const t = world();
  const senders = await Promise.all(['rauf', 'samir', 'tural', 'ulvi', 'vusal'].map((n) => someone(t, `${n}@alpha.example`)));
  await t.A.e.syncContacts();
  for (const w of senders) {
    for (let i = 0; i < 90; i++) await w.raw(aylin, 1, text(t, long));
  }
  await t.A.e.pollOnce();
  const d = t.A.e.vault.data;
  const kept = senders.map((w) => d.convs[w.cert.address].filter((m) => m.dir === 'in').length);
  // 415 fit in 16 MiB: the last sender has 55 kept and a line.
  assert.deepEqual(kept, [90, 90, 90, 90, 55]);
  assert.deepEqual(senders.map((w) => d.convs[w.cert.address].filter((m) => m.dir === 'system').map((m) => m.text)), [[], [], [], [], [DOMAIN]]);
});

test('past 256 MiB of messages nothing more that comes is kept, a line and the window say so, until there is room again', { timeout: 60000 }, async () => {
  const s = await both();
  const d = s.A.e.vault.data;
  d.convs['old@alpha.example'] = [{ id: 'O'.repeat(22), dir: 'in', kind: 'text', text: 'x'.repeat(128 << 20), at: s.now - DAY, received: s.now - DAY }];
  await s.N1.raw(aylin, 1, text(s, 'one'));
  await s.N1.raw(aylin, 1, text(s, 'two'));
  await s.A.e.pollOnce();
  assert.deepEqual([s.A.texts(nigar), s.A.e.snapshot({ open: null }).full], [[FULL], true]);
  delete d.convs['old@alpha.example'];
  await s.N1.raw(aylin, 1, text(s, 'three'));
  await s.A.e.pollOnce();
  assert.deepEqual([s.A.texts(nigar), s.A.e.snapshot({ open: null }).full], [[FULL, 'in: three'], false]);

  // A message the person deletes makes room at once.
  const [old] = d.convs['old@alpha.example'] = [{ id: 'P'.repeat(22), dir: 'in', kind: 'text', text: 'x'.repeat(128 << 20), at: s.now - DAY, received: s.now - DAY }];
  await s.N1.raw(aylin, 1, text(s, 'four'));
  await s.A.e.pollOnce();
  assert.equal(s.A.e.snapshot({ open: null }).full, true);
  await s.A.e.deleteForMe('old@alpha.example', old.id, false);
  assert.equal(s.A.e.snapshot({ open: null }).full, false);

  // So does one they delete on another of their computers.
  const other = s.add(aylin, 2);
  await other.e.syncContacts();
  await s.A.e.syncContacts();
  d.convs['old@alpha.example'] = [{ ...old, id: 'R'.repeat(22) }];
  await s.N1.raw(aylin, 1, text(s, 'five'));
  await s.A.e.pollOnce();
  assert.equal(s.A.e.snapshot({ open: null }).full, true);
  await other.raw(aylin, 1, { v: 1, kind: 'delete', id: 'delete-word-00000', to: 'old@alpha.example', of: 'R'.repeat(22), mine: false, at: s.now });
  await s.A.e.pollOnce();
  assert.equal(s.A.e.snapshot({ open: null }).full, false);
});

// F6: each message that did not open left a line of its own, and no bound
// counted them.
const garbage = (cert) => ({ id: crypto.randomUUID(), from: cert.address, fromDevice: cert.device, fromCert: cert, type: Signal.CiphertextMessageType.Whisper, body: b64(crypto.randomBytes(80)) });

test('messages that do not open leave one line a day in a conversation, which says how many and goes to the end', { timeout: 60000 }, async () => {
  const s = await both();
  for (let i = 0; i < 400; i++) box(s).push(garbage(s.N1.cert));
  await s.N1.raw(aylin, 1, text(s, 'Salam.'));
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), [droppedToday(400), 'in: Salam.']);
  // One more that day is told of below what came since, not above it.
  box(s).push(garbage(s.N1.cert));
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['in: Salam.', droppedToday(401)]);
  // The next day has a line of its own.
  s.now += DAY;
  box(s).push(garbage(s.N1.cert));
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['in: Salam.', droppedToday(401), DROPPED]);
  // A line that went meanwhile, as an organization's choice of days may take
  // it, is written anew.
  s.A.e.vault.data.convs[nigar].pop();
  box(s).push(garbage(s.N1.cert));
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['in: Salam.', droppedToday(401), droppedToday(2)]);
  // The keys are in step all the while, and someone blocked leaves none.
  await s.A.e.block(nigar);
  box(s).push(garbage(s.N1.cert));
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), droppedToday(2));
});

test('one organization\'s people get at most 200 such lines a day in all, and what they leave goes with them', { timeout: 60000 }, async () => {
  const s = world();
  s.A.e.vault.data.people = [];
  const people = Array.from({ length: 230 }, (_, i) => certified(`x${i}@alpha.example`));
  const base = s.A.e.net.request;
  let listed = people;
  s.A.e.net.request = async (method, url, opts) => {
    const r = await base(method, url, opts);
    if (new URL(url).pathname !== '/api/v1/contacts') return r;
    return { ...r, people: [...r.people, ...listed.map((c) => ({ address: c.address, name: c.name, devices: [c] }))] };
  };
  await s.A.e.syncContacts();
  const d = s.A.e.vault.data;
  // Twice each: the second is counted in the line the first left.
  for (const round of [1, 2]) {
    for (const c of people) box(s).push(garbage(c));
    await s.A.e.pollOnce();
    assert.equal(made(d.convs).length, 200);
    assert.deepEqual(s.A.texts('x0@alpha.example'), [round === 1 ? DROPPED : droppedToday(2)]);
    assert.deepEqual(s.A.texts('x229@alpha.example'), []);
  }
  assert.equal(s.A.logged.filter((l) => l === 'messages from alpha.example are dropped in too many conversations today: no more lines say so').length, 1);
  // Someone who wrote keeps the conversation, someone blocked too; one of
  // lines alone goes with the person.
  d.convs['x1@alpha.example'].push({ id: 'C'.repeat(22), dir: 'in', kind: 'text', text: 'hi', at: s.now, received: s.now });
  d.blocked = { 'x2@alpha.example': s.now };
  d.signal.sessions['x3@alpha.example.1'] = d.signal.sessions[`${nigar}.1`] || 'AA';
  listed = people.slice(4);
  await s.A.e.syncContacts();
  assert.deepEqual(made(d.convs).slice(0, 3), ['x1@alpha.example', 'x2@alpha.example', 'x4@alpha.example']);
  listed = [];
  await s.A.e.syncContacts();
  assert.deepEqual(made(d.convs), ['x1@alpha.example', 'x2@alpha.example']);
  assert.deepEqual(s.A.e.snapshot({}).people.filter((p) => p.address.startsWith('x')).map((p) => p.address), ['x1@alpha.example', 'x2@alpha.example']);
});

// S50: pins of people a list no longer names.
test('the pins of people no longer listed go once this app holds nothing of them, and a list naming new people each time grows nothing', { timeout: 30000 }, async () => {
  const s = world();
  const kinds = ['conv', 'session', 'blocked', 'left', 'outbox', 'waiting', 'nothing'];
  for (const k of kinds) await someone(s, `${k}@alpha.example`);
  await s.A.e.syncContacts();
  const d = s.A.e.vault.data;
  const at = (k) => `${k}@alpha.example`;
  d.convs[at('conv')] = [{ id: 'C'.repeat(22), dir: 'in', kind: 'text', text: 'hi', at: s.now, received: s.now }];
  d.signal.sessions[`${at('session')}.1`] = d.signal.sessions[`${aylin}.1`] || 'AA';
  d.blocked = { [at('blocked')]: s.now };
  d.left = { [at('left')]: { name: 'left', at: s.now } };
  d.outbox.push({ to: at('outbox'), payload: { v: 1, kind: 'text', id: newId(), text: 'x', at: s.now } });
  d.waiting = [{ env: { id: 'w', from: at('waiting'), fromDevice: 1 }, size: 10, arrived: s.now, received: s.now }];
  for (const k of kinds) delete s.listed[at(k)];
  await s.A.e.syncContacts();
  assert.deepEqual(Object.keys(d.pins).sort(), [aylin, ...kinds.filter((k) => k !== 'nothing').map(at), nigar].sort());
  // Named again, they are taken as new.
  s.listed[at('nothing')] = [1];
  await s.A.e.syncContacts();
  assert.ok(Object.hasOwn(d.pins, at('nothing')));

  // A list naming 200 new people at each read.
  let round = 0;
  const base = s.A.e.net.request;
  s.A.e.net.request = async (method, url, opts) => {
    const r = await base(method, url, opts);
    if (new URL(url).pathname !== '/api/v1/contacts') return r;
    round++;
    const people = Array.from({ length: 200 }, (_, i) => {
      const a = `p${round}x${i}@alpha.example`;
      return { address: a, name: 'P', devices: [{ ...certified(a) }] };
    });
    return { ...r, people: [...r.people, ...people] };
  };
  for (let i = 0; i < 5; i++) await s.A.e.syncContacts(true);
  assert.equal(Object.keys(d.pins).filter((a) => a.startsWith('p')).length, 200);
});

// F20: a session kept the keys of whoever a list ever named, for good.
test('of people no longer listed whom this app only has a session with, 200 of each organization stay, the last to leave', { timeout: 30000 }, async () => {
  const s = world();
  await s.A.e.syncContacts();
  const d = s.A.e.vault.data;
  const session = Object.values(d.signal.sessions)[0] || 'AA';
  const add = (a) => {
    d.pins[a] = { name: 'x', devices: { 1: { identityKey: 'k', issued: 1 } }, gone: {} };
    d.signal.sessions[`${a}.1`] = session;
    d.signal.sessions[`${a}.2`] = session;
  };
  const here = (domain, k) => Object.keys(d.pins).filter((a) => a.startsWith(k) && a.endsWith('@' + domain)).length;
  const sessions = (k) => Object.keys(d.signal.sessions).filter((a) => a.startsWith(k)).length;
  const listed = await someone(s, 'back@alpha.example');
  await listed.e.sendText(aylin, 'hi');
  await s.A.e.pollOnce();
  delete d.convs['back@alpha.example'];
  delete s.listed['back@alpha.example'];
  for (let i = 0; i < 150; i++) add(`first${i}@alpha.example`);
  add('talked@alpha.example');
  d.convs['talked@alpha.example'] = [{ id: 'C'.repeat(22), dir: 'in', kind: 'text', text: 'hi', at: s.now, received: s.now }];
  for (let i = 0; i < 150; i++) add(`first${i}@beta.example`);
  await s.A.e.syncContacts(true);
  assert.deepEqual([here('alpha.example', 'first'), here('beta.example', 'first')], [150, 150], 'under the number nothing goes');
  s.now += DAY;
  // Listed again meanwhile, one counts as left anew, and what they send opens.
  s.listed['back@alpha.example'] = [1];
  await s.A.e.syncContacts(true);
  await listed.e.sendText(aylin, 'back again');
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts('back@alpha.example'), ['in: back again']);
  delete d.convs['back@alpha.example'];
  delete s.listed['back@alpha.example'];
  for (let i = 0; i < 150; i++) add(`second${i}@alpha.example`);
  await s.A.e.syncContacts(true);
  assert.deepEqual([here('alpha.example', 'first'), here('alpha.example', 'second'), here('alpha.example', 'back')], [49, 150, 1]);
  assert.deepEqual([sessions('first'), sessions('second')], [2 * (49 + 150), 300], 'their sessions go with them');
  assert.equal(here('beta.example', 'first'), 150, 'another organization has its own number');
  assert.ok(d.pins['talked@alpha.example'] && d.signal.sessions['talked@alpha.example.1'], 'a conversation keeps its keys');
  // Whoever is left stays from then on, by the time they left.
  s.now += DAY;
  await s.A.e.syncContacts(true);
  assert.equal(here('alpha.example', 'first'), 49);
});

// The window gets the conversation it has open alone (S37).
test('the window gets the conversation it has open alone, its newest messages, and how many came before', () => {
  const s = world();
  const d = s.A.e.vault.data;
  d.people = [{ address: nigar, name: names[nigar], domain: 'alpha.example' }];
  d.convs[nigar] = Array.from({ length: SHOWN + 5 }, (_, i) => ({ id: `m${i}`.padEnd(22, 'x'), dir: 'in', kind: 'text', text: 't' + i, at: s.now, received: s.now }));
  d.convs['other@alpha.example'] = [{ id: 'o'.repeat(22), dir: 'in', kind: 'text', text: 'other', at: s.now, received: s.now }];
  const v = s.A.e.snapshot({ open: nigar });
  assert.deepEqual([Object.keys(v.convs), v.convs[nigar].length, v.convs[nigar][0].text, v.convs[nigar].at(-1).text, v.earlier, v.talked],
    [[nigar], SHOWN, 't5', `t${SHOWN + 4}`, 5, true]);
  const more = s.A.e.snapshot({ open: nigar, count: SHOWN * 2 });
  assert.deepEqual([more.convs[nigar].length, more.earlier], [SHOWN + 5, 0]);
  for (const open of [null, 'nobody@alpha.example', '__proto__', 'constructor', 'toString', 7]) {
    assert.deepEqual([s.A.e.snapshot({ open }).convs, s.A.e.snapshot({ open }).earlier], [{}, 0], String(open));
  }
  for (const count of [0, -1, 1.5, 'all', Infinity]) assert.equal(s.A.e.snapshot({ open: nigar, count }).convs[nigar].length, SHOWN, String(count));
  // The list still counts what is unread in every conversation.
  assert.equal(s.A.e.snapshot({ open: null }).people.find((p) => p.address === nigar).unread, SHOWN + 5);
  d.convs = {};
  assert.equal(s.A.e.snapshot({ open: null }).talked, false);
});

// S50: a directory that changes every few seconds.
test('a change in the directory is read no sooner than DIRECTORY_GAP after the last read', { timeout: 30000 }, async () => {
  const s = world();
  const A = s.A;
  let version = 1;
  let polls = 0;
  const base = A.e.net.request;
  A.e.net.request = async (method, url, opts) => {
    const path = new URL(url).pathname;
    if (path === '/api/v1/inbox') {
      // A second goes by at each poll, and the directory changes each time.
      polls++;
      s.now += 1000;
      version++;
      await new Promise((r) => setTimeout(r, 1));
      return { envelopes: [], directory: version };
    }
    const r = await base(method, url, opts);
    return path === '/api/v1/contacts' ? { ...r, directory: version } : r;
  };
  A.e.start();
  while (polls < 240) await new Promise((r) => setTimeout(r, 5));
  await A.e.stop();
  // Four minutes, read at the start and then once in each 30 seconds.
  assert.ok(A.reads >= 5 && A.reads <= 10, `read ${A.reads} times`);
});
