// A person's devices changing under a conversation. A message says whose
// devices it must all reach, and takes in one the server says it left out
// (C30). A removed device that comes back is told of, what it sent before
// says where it came from, and after 31 days nothing from it is taken (S43).
// Every device here is an app with real libsignal keys; the server between
// them is played by the test.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import * as Signal from '@signalapp/libsignal-client';
import { Engine } from '../src/core/engine.mjs';
import { HttpError } from '../src/core/net.mjs';
import { b64, sign, ContextDevice, ContextLeft } from '../src/core/proto.mjs';

const pair = crypto.generateKeyPairSync('ed25519');
const alpha = { key: b64(pair.publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey: pair.privateKey };
const aylin = 'aylin@alpha.example';
const nigar = 'nigar@alpha.example';
const names = { [aylin]: 'Aylin Məmmədova', [nigar]: 'Nigar Quliyeva' };
const MIN = 60000;
const DAY = 24 * 60 * MIN;
const BACK = "A device that was removed from Nigar Quliyeva's account is back. It was confirmed by alpha.example. This is not usual: ask Nigar Quliyeva about it by phone or in person.";
const LATE = 'A message came from a device that Nigar Quliyeva no longer has. It was refused.';
const CHANGED = "That person's devices changed. Try again.";

// world is a server with Aylin's device 1 and Nigar's devices 1 and 2. listed
// is the directory, by address; s.add makes one more device, listed or not.
// What is sent waits in the box of the device it is for.
function world() {
  const s = { now: Date.now(), listed: {}, devices: {}, box: {}, left: [] };
  s.add = (address, id, listed = true) => {
    const d = device(s, address, id);
    s.devices[`${address}.${id}`] = d;
    s.box[`${address}.${id}`] = [];
    if (listed) s.listed[address] = [...(s.listed[address] || []), id];
    return d;
  };
  s.A = s.add(aylin, 1);
  s.N1 = s.add(nigar, 1);
  s.N2 = s.add(nigar, 2);
  return s;
}

// device is one of someone's devices: an app joined with real keys. Its sends
// go to w.refuse first, which may throw the server's refusal.
function device(s, address, id) {
  const identity = Signal.PrivateKey.generate();
  const c = { address, name: names[address], device: id, identityKey: b64(identity.getPublicKey().serialize()), authKey: b64(crypto.randomBytes(32)), issued: 1000 + id };
  const cert = { ...c, sig: sign(alpha.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
  const auth = crypto.generateKeyPairSync('ed25519');
  const spk = Signal.PrivateKey.generate();
  const kem = Signal.KEMKeyPair.generate();
  const spkSig = identity.sign(spk.getPublicKey().serialize());
  const kemSig = identity.sign(kem.getPublicKey().serialize());
  const w = { cert, sends: [], reads: 0, bad: false, refuse: () => {}, logged: [] };
  w.bundle = () => ({ cert, registrationId: 5, signedPreKey: { id: 1, pub: b64(spk.getPublicKey().serialize()), sig: w.bad ? 'AA' : b64(spkSig) },
    kyberPreKey: { id: 1, pub: b64(kem.getPublicKey().serialize()), sig: b64(kemSig) } });
  const data = {
    v: 1, retention: 0, orgs: {}, people: [], read: {}, notices: [], outbox: [], convs: {},
    signal: { sessions: {}, prekeys: {}, kyberUsed: [], nextPreKey: 1,
      signed: { 1: b64(Signal.SignedPreKeyRecord.new(1, s.now, spk.getPublicKey(), spk, spkSig).serialize()) },
      kyber: { 1: b64(Signal.KyberPreKeyRecord.new(1, s.now, kem, kemSig).serialize()) } },
    pins: { [address]: { name: c.name, devices: { [id]: { identityKey: c.identityKey, issued: c.issued } }, gone: {} } },
    me: { address, name: c.name, device: id, domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: alpha.key, orgName: 'Alpha LLC',
      cert, auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })), identity: b64(identity.serialize()), registrationId: 5 },
  };
  const request = async (method, url, opts = {}) => {
    const u = new URL(url);
    switch (u.pathname) {
      case '/api/v1/session/challenge': return { nonce: 'n' };
      case '/api/v1/session': return { token: 't' };
      case '/api/v1/contacts':
        w.reads++;
        return { orgs: [{ domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key }], left: s.left, directory: 1, retention: 0,
          people: Object.entries(s.listed).filter(([a]) => !s.left.some((l) => l.address === a))
            .map(([a, ids]) => ({ address: a, name: names[a], devices: ids.map((n) => s.devices[`${a}.${n}`].cert) })) };
      case '/api/v1/keys': {
        const a = u.searchParams.get('address');
        const named = u.searchParams.getAll('device').map(Number);
        return { bundles: s.listed[a].filter((n) => !named.length || named.includes(n)).map((n) => s.devices[`${a}.${n}`].bundle()) };
      }
      case '/api/v1/send':
        w.sends.push({ every: u.searchParams.getAll('every'), without: u.searchParams.getAll('without'), to: opts.body.envelopes.map((e) => `${e.to.split('@')[0]}.${e.toDevice}`) });
        w.refuse(w.sends.length);
        for (const e of opts.body.envelopes) {
          s.box[`${e.to}.${e.toDevice}`].push({ id: crypto.randomUUID(), from: address, fromDevice: id, fromCert: cert, type: e.type, body: e.body, blobs: e.blobs });
        }
        return { ids: [] };
      case '/api/v1/blobs': return { id: 'B'.repeat(22) };
      case '/api/v1/inbox': return { envelopes: s.box[`${address}.${id}`].splice(0) };
      case '/api/v1/inbox/ack': return {};
    }
    throw new Error('not asked here: ' + u.pathname);
  };
  w.e = new Engine({ data, save: async () => {} }, { txt: async () => { throw new Error('no DNS here'); }, request },
    { appVersion: '0.2.0', log: (line) => w.logged.push(line), clock: () => s.now });
  w.conv = (a) => w.e.snapshot().convs[a] || [];
  w.texts = (a) => w.conv(a).map((m) => (m.dir === 'system' ? m.text : `${m.dir}${m.gone ? ' (gone)' : ''}: ${m.text ?? m.file.name}`));
  w.last = () => w.sends.at(-1);
  w.pins = (a) => Object.keys(w.e.vault.data.pins[a].devices).map(Number);
  return w;
}

// missing is the server's refusal of a message that leaves devices out.
const missing = (devices) => new HttpError(409, CHANGED, { error: CHANGED, missing: devices });

test('a message says whose devices it must all reach, and which of them it leaves out', async () => {
  const s = world();
  s.add(aylin, 2);
  await s.A.e.syncContacts();
  // A message goes to everyone's devices, a receipt has no copies, and what
  // is passed on to one's own devices goes to those alone.
  await s.A.e.sendText(nigar, 'Salam.');
  assert.deepEqual(s.A.last(), { every: ['to', 'own'], without: [], to: ['nigar.1', 'nigar.2', 'aylin.2'] });
  await s.A.e.sendFile(nigar, { name: 'plan.pdf', type: 'application/pdf', data: Buffer.from('plan') });
  assert.deepEqual(s.A.last(), { every: ['to', 'own'], without: [], to: ['nigar.1', 'nigar.2', 'aylin.2'] });
  await s.A.e.block(nigar);
  assert.deepEqual(s.A.last(), { every: ['own'], without: [], to: ['aylin.2'] });
  await s.N1.e.syncContacts();
  await s.N1.e.pollOnce();
  assert.deepEqual(s.N1.last(), { every: ['to'], without: [], to: ['aylin.1', 'aylin.2'] });
  await s.A.e.unblock(nigar);

  // Devices whose keys do not check out are named as left out, each with
  // whose it is.
  s.add(nigar, 3).bad = true;
  s.add(aylin, 3).bad = true;
  await s.A.e.syncContacts();
  await s.A.e.sendText(nigar, 'Not to the new ones yet.');
  assert.deepEqual(s.A.last(), { every: ['to', 'own'], without: ['to.3', 'own.3'], to: ['nigar.1', 'nigar.2', 'aylin.2'] });
});

test('one\'s own new device is asked about even when this app knows of none', async () => {
  const s = world();
  await s.A.e.syncContacts();
  await s.A.e.sendText(nigar, 'No copies.');
  assert.deepEqual(s.A.last(), { every: ['to', 'own'], without: [], to: ['nigar.1', 'nigar.2'] });
  s.add(aylin, 2);
  s.A.refuse = (n) => { if (n === 2) throw missing({ own: [2] }); };
  await s.A.e.sendText(nigar, 'One copy.');
  assert.deepEqual(s.A.last(), { every: ['to', 'own'], without: [], to: ['nigar.1', 'nigar.2', 'aylin.2'] });
  assert.equal(s.A.conv(nigar).at(-1).status, 'sent');
});

test('a message the server says leaves out a new device goes again, to that one too, and once to each', async () => {
  const s = world();
  await s.A.e.syncContacts();
  await s.A.e.sendText(nigar, 'One.');
  const N3 = s.add(nigar, 3);
  const reads = s.A.reads;
  s.A.refuse = (n) => { if (n === 2) throw missing({ to: [3] }); };
  await s.A.e.sendText(nigar, 'Two.');
  assert.equal(s.A.sends.length, 3);
  assert.equal(s.A.reads, reads + 1);
  assert.deepEqual(s.A.last().to, ['nigar.1', 'nigar.2', 'nigar.3']);
  for (const n of [s.N1, s.N2, N3]) {
    await n.e.syncContacts();
    await n.e.pollOnce();
  }
  assert.deepEqual(s.N1.texts(aylin), ['in: One.', 'in: Two.']);
  assert.deepEqual(N3.texts(aylin), ['in: Two.']);
  assert.deepEqual(s.A.texts(nigar), ['out: One.', 'out: Two.', 'Nigar Quliyeva added a device. It was confirmed by alpha.example.']);
});

test('a device the server asks for and the app does not take stops no message', async () => {
  const s = world();
  await s.A.e.syncContacts();
  // The directory does not list 3 or 9, whatever the server's refusal says;
  // the app reads it once, sends without them and says so.
  const wants = (q) => { if (!q.without.includes('to.3') || !q.without.includes('to.9')) throw missing({ to: [3, 9] }); };
  s.A.refuse = () => wants(s.A.last());
  let reads = s.A.reads;
  await s.A.e.sendText(nigar, 'One.');
  assert.equal(s.A.reads, reads + 1);
  assert.deepEqual(s.A.last(), { every: ['to', 'own'], without: ['to.3', 'to.9'], to: ['nigar.1', 'nigar.2'] });
  // The next ones say so at once, until the directory is read again.
  await s.A.e.sendText(nigar, 'Two.');
  assert.deepEqual([s.A.reads, s.A.sends.length], [reads + 1, 3]);
  await s.A.e.syncContacts();
  reads = s.A.reads;
  await s.A.e.sendText(nigar, 'Three.');
  assert.deepEqual([s.A.reads, s.A.sends.length], [reads + 1, 5]);
  assert.ok(s.A.conv(nigar).every((m) => m.status === 'sent'));

  // What is no list of device numbers asks for nothing.
  for (const odd of [{ to: [0, -1, 1.5, 128, '7', null, 1] }, { to: 'all' }, { to: null }, { other: [3] }, []]) {
    await s.A.e.syncContacts();
    let refused = false;
    s.A.refuse = () => { if (!refused) { refused = true; throw missing(odd); } };
    await s.A.e.sendText(nigar, 'Odd.');
    assert.deepEqual([refused, s.A.last().without], [true, []], JSON.stringify(odd));
  }
  // It names no more devices than a person may have.
  await s.A.e.syncContacts();
  let first = true;
  s.A.refuse = () => { if (first) { first = false; throw missing({ to: [11, 12, 13, 14, 15, 16, 17] }); } };
  await s.A.e.sendText(nigar, 'Many.');
  assert.deepEqual(s.A.last().without, ['to.11', 'to.12', 'to.13', 'to.14', 'to.15']);
});

test('a message whose devices keep changing waits; one refused for another reason does not', async () => {
  const s = world();
  await s.A.e.syncContacts();
  s.A.refuse = () => { throw missing({ to: [3] }); };
  await s.A.e.sendText(nigar, 'Waits.');
  assert.equal(s.A.sends.length, 2, 'tried more than twice at once');
  assert.equal(s.A.conv(nigar).at(-1).status, 'waiting');
  s.A.refuse = () => {};
  s.now += 60 * MIN;
  await s.A.e.flushOutbox();
  assert.equal(s.A.conv(nigar).at(-1).status, 'sent');
  s.A.refuse = () => { throw new HttpError(409, CHANGED, { error: CHANGED }); };
  await assert.rejects(s.A.e.sendText(nigar, 'A device that went.'), { message: CHANGED });
  assert.equal(s.A.conv(nigar).at(-1).status, 'failed');
});

// removed has Nigar's second device removed, with a message of its own on
// the way to Aylin. Both know each other from before.
async function removed(s) {
  for (const w of [s.A, s.N1, s.N2]) await w.e.syncContacts();
  await s.N2.e.sendText(aylin, 'From my laptop.');
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['in: From my laptop.']);
  await s.N2.e.sendText(aylin, 'Sent before it went.');
  s.listed[nigar] = [1];
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.pins(nigar), [1]);
}

test('what a removed device sent says where it came from, and 31 days after it went nothing from it is taken', async () => {
  const s = world();
  await removed(s);
  const wentAt = s.now;
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['in: From my laptop.', 'in (gone): Sent before it went.']);
  // Whoever holds the device now, with a server that still takes it in.
  await s.N2.e.sendFile(aylin, { name: 'invoice.pdf', type: 'application/pdf', data: Buffer.from('x') });
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in (gone): invoice.pdf');
  // Her other device is as before.
  await s.N1.e.sendText(aylin, 'From my computer.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in: From my computer.');

  // Reading the directory again does not start the days anew.
  s.now = wentAt + 20 * DAY;
  await s.A.e.syncContacts();
  s.now = wentAt + 31 * DAY;
  await s.N2.e.sendText(aylin, 'The last one.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in (gone): The last one.');
  s.now += 1;
  await s.N2.e.sendText(aylin, 'Too late.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), LATE);
  assert.ok(!JSON.stringify(s.A.e.vault.data).includes('Too late.'));
  await s.N1.e.sendText(aylin, 'Still here.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in: Still here.');
});

test('a removed device that comes back is told of each time, and gets messages again', async () => {
  const s = world();
  await removed(s);
  await s.A.e.pollOnce();
  for (const times of [1, 2]) {
    s.listed[nigar] = [1, 2];
    await s.A.e.syncContacts();
    await s.A.e.syncContacts();
    assert.equal(s.A.texts(nigar).filter((t) => t === BACK).length, times);
    assert.deepEqual(s.A.pins(nigar), [1, 2]);
    s.listed[nigar] = [1];
    await s.A.e.syncContacts();
    assert.deepEqual(s.A.pins(nigar), [1]);
  }
  // Back on the list, it has its days again, and its messages say nothing.
  s.now += 40 * DAY;
  s.listed[nigar] = [1, 2];
  await s.A.e.syncContacts();
  await s.N2.e.sendText(aylin, 'Back.');
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar).slice(-2), [BACK, 'in: Back.']);
});

test('a device known from its message alone is told of once, and its messages are marked only after the directory dropped it', async () => {
  const s = world();
  for (const w of [s.A, s.N1]) await w.e.syncContacts();
  await s.N1.e.sendText(aylin, 'Salam.');
  await s.A.e.pollOnce();
  // An older copy of the directory does not have Nigar's new device yet.
  const added = 'Nigar Quliyeva added a device. It was confirmed by alpha.example.';
  const N3 = s.add(nigar, 3, false);
  await N3.e.syncContacts();
  await N3.e.sendText(aylin, 'From my new one.');
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['in: Salam.', added, 'in: From my new one.']);
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.pins(nigar), [1, 2], 'a device the directory does not list gets messages');
  await N3.e.sendText(aylin, 'Again.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in: Again.');
  s.listed[nigar] = [1, 2, 3];
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.pins(nigar), [1, 2, 3]);
  assert.equal(s.A.conv(nigar).length, 4, 'told of twice');
  // Listed once, it is like any other: removed, its messages say so, and
  // back, it is told of.
  s.listed[nigar] = [1, 2];
  await s.A.e.syncContacts();
  await N3.e.sendText(aylin, 'Removed.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in (gone): Removed.');
  s.listed[nigar] = [1, 2, 3];
  await s.A.e.syncContacts();
  assert.equal(s.A.texts(nigar).at(-1), BACK);

  // One pinned from its message and listed before any list left it out.
  const N4 = s.add(nigar, 4, false);
  await N4.e.syncContacts();
  await N4.e.sendText(aylin, 'Four.');
  await s.A.e.pollOnce();
  s.listed[nigar] = [1, 2, 3, 4];
  await s.A.e.syncContacts();
  s.listed[nigar] = [1, 2, 3];
  await s.A.e.syncContacts();
  s.listed[nigar] = [1, 2, 3, 4];
  await s.A.e.syncContacts();
  assert.equal(s.A.texts(nigar).at(-1), BACK);

  // One never listed is refused too, 31 days after the first list without it.
  const N5 = s.add(nigar, 5, false);
  s.listed[nigar] = [1, 2, 3];
  await s.A.e.syncContacts();
  await N5.e.syncContacts();
  await N5.e.sendText(aylin, 'Five.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in: Five.');
  await s.A.e.syncContacts();
  s.now += 31 * DAY + 1;
  await N5.e.sendText(aylin, 'Never listed.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), LATE);
});

test('one\'s own removed device: its copies say so, 31 days later they are refused, and back on the account it is told of', async () => {
  const s = world();
  const A2 = s.add(aylin, 2);
  for (const w of [s.A, A2]) await w.e.syncContacts();
  await A2.e.sendText(nigar, 'From my laptop.');
  s.listed[aylin] = [1];
  await s.A.e.syncContacts();
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.texts(nigar), ['out (gone): From my laptop.']);
  await A2.e.sendFile(nigar, { name: 'plan.pdf', type: 'application/pdf', data: Buffer.from('plan') });
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'out (gone): plan.pdf');
  s.now += 31 * DAY + 1;
  await A2.e.sendText(nigar, 'Made up.');
  await s.A.e.pollOnce();
  assert.equal(s.A.conv(nigar).length, 2);
  assert.equal(s.A.e.vault.data.convs[aylin], undefined, 'a conversation with oneself');

  s.listed[aylin] = [1, 2];
  await s.A.e.syncContacts();
  await s.A.e.syncContacts();
  const [notice, ...more] = s.A.e.snapshot().added;
  assert.deepEqual([notice.device, notice.back, more.length], [2, true, 0]);
  // Removed again, the notice goes with it.
  s.listed[aylin] = [1];
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.e.snapshot().added, []);
});

test('mail from someone who left is taken for 31 days after the day they left, and then refused', async () => {
  const s = world();
  for (const w of [s.A, s.N1]) await w.e.syncContacts();
  await s.N1.e.sendText(aylin, 'Salam.');
  await s.N1.e.sendText(aylin, 'Goodbye.');
  const [first, second] = s.box[`${aylin}.1`].splice(0);
  s.box[`${aylin}.1`].push(first);
  await s.A.e.pollOnce();
  const left = Math.floor(s.now / 1000);
  s.left = [{ address: nigar, name: names[nigar], left, sig: sign(alpha.privateKey, ContextLeft, nigar, names[nigar], String(left)) }];
  await s.A.e.syncContacts();
  s.now = left * 1000 + 31 * DAY;
  s.box[`${aylin}.1`].push(second);
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in: Goodbye.');
  s.now += 1;
  await s.N1.e.sendText(aylin, 'In her name.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), LATE);
});

test('a vault from before keeps the removed devices it knew, from now on for 31 days, also in what is set aside', async () => {
  const s = world();
  await removed(s);
  const data = s.A.e.vault.data;
  const { identityKey } = data.pins[nigar].gone[2];
  const old = () => ({ [nigar]: { name: 'Nigar', devices: {}, gone: { 2: identityKey } } });
  data.pins[nigar].gone = { 2: identityKey };
  const aside = { read: {}, pins: { 'x@y.example': null }, held: { pins: old() }, kept: { v: 1, pins: old(), held: { pins: old() } } };
  s.now += 5 * DAY;
  new Engine({ data: aside, save: async () => {} }, null, { clock: () => s.now });
  for (const pins of [aside.held.pins, aside.kept.pins, aside.kept.held.pins]) assert.deepEqual(pins[nigar].gone, { 2: { identityKey, at: s.now } });
  // Started again, it counts on from there.
  new Engine({ data: aside, save: async () => {} }, null, { clock: () => s.now + DAY });
  assert.equal(aside.kept.pins[nigar].gone[2].at, s.now);
  const at = s.now;
  s.A.e = new Engine(s.A.e.vault, s.A.e.net, { appVersion: '0.2.0', clock: () => s.now });
  assert.deepEqual(data.pins[nigar].gone, { 2: { identityKey, at } });
  s.now = at + 31 * DAY;
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(nigar).at(-1), 'in (gone): Sent before it went.');
  s.listed[nigar] = [1, 2];
  await s.A.e.syncContacts();
  assert.equal(s.A.texts(nigar).at(-1), BACK);
});
