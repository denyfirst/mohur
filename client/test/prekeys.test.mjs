// One-time prekeys and asking for keys (S4, S12, S29, C31). An app asks its
// server for the keys of only the devices it has no session with, and waits
// before asking again for one whose keys did not check out. It forgets the
// one-time prekeys its server handed out once no message can name them, and
// keeps at most 1,000 of those; their ids go round within 1..2^24; a batch
// the server refused is offered again rather than another made; and the
// signed pair and the mail go on when the top-up fails. Our server's answers
// are chosen by the test; the people written to have real libsignal keys.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import * as Signal from '@signalapp/libsignal-client';
import { Engine } from '../src/core/engine.mjs';
import { HttpError, Unreachable } from '../src/core/net.mjs';
import { b64, sign, ContextDevice } from '../src/core/proto.mjs';

const pair = crypto.generateKeyPairSync('ed25519');
const alpha = { key: b64(pair.publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey: pair.privateKey };
const me = 'aylin@alpha.example';
const nigar = 'nigar@alpha.example';
const MIN = 60000;
const DAY = 24 * 60 * MIN;
const LAST = 2 ** 24;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// never is an answer that does not come.
const never = () => new Promise(() => {});
const range = (from, to) => Array.from({ length: to - from + 1 }, (_, i) => from + i);

async function until(ok, ms = 3000) {
  for (const end = Date.now() + ms; !ok(); await sleep(10)) {
    if (Date.now() > end) throw new Error('timed out');
  }
}

// device is one of someone's devices, certified by alpha, with real keys.
// Each ask for its keys hands out a new signed pair, as a server would; a bad
// one does not check out. One out of range has a post-quantum key whose first
// number is 3329, one more than such a key can hold, signed as it is.
function device(address, name, id) {
  const identity = Signal.PrivateKey.generate();
  const c = { address, name, device: id, identityKey: b64(identity.getPublicKey().serialize()), authKey: b64(crypto.randomBytes(32)), issued: 1001 };
  const cert = { ...c, sig: sign(alpha.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
  const bundle = (bad, outOfRange) => {
    const spk = Signal.PrivateKey.generate().getPublicKey().serialize();
    const kem = Signal.KEMKeyPair.generate().getPublicKey().serialize();
    if (outOfRange) [kem[1], kem[2]] = [0x01, (kem[2] & 0xf0) | 0x0d];
    const signed = bad ? { id: 1, pub: 'AA', sig: 'AA' } : { id: 1, pub: b64(spk), sig: b64(identity.sign(spk)) };
    return { cert, registrationId: 7, signedPreKey: signed, kyberPreKey: { id: 1, pub: b64(kem), sig: b64(identity.sign(kem)) } };
  };
  return { identity, cert, bundle };
}

// app is Aylin's device 1, joined, with her devices 2 and 3 and Nigar's
// devices 1 to 3. Our server lists them all, hands out keys for the devices
// an ask names (every one when it names none), and holds the one-time
// prekeys in w.held, in the order it hands them out, at most 200.
function app() {
  const mine = device(me, 'Aylin', 1);
  const devices = { [me]: [mine, device(me, 'Aylin', 2), device(me, 'Aylin', 3)], [nigar]: [1, 2, 3].map((id) => device(nigar, 'Nigar', id)) };
  const auth = crypto.generateKeyPairSync('ed25519');
  const spk = Signal.PrivateKey.generate();
  const kem = Signal.KEMKeyPair.generate();
  const w = {
    now: Date.now(), saved: [], logged: [], asks: [], sends: [], posts: [], held: [], signed: 1, bad: new Set(), outOfRange: new Set(), waits: 0,
    // heldAnswer and postAnswer, when set, answer in the server's place.
    heldAnswer: null, postAnswer: null,
  };
  const data = {
    v: 1, retention: 0, orgs: {}, people: [], read: {}, notices: [], outbox: [], convs: {},
    signal: { sessions: {}, prekeys: {}, kyberUsed: [], nextPreKey: 1,
      signed: { 1: b64(Signal.SignedPreKeyRecord.new(1, w.now, spk.getPublicKey(), spk, mine.identity.sign(spk.getPublicKey().serialize())).serialize()) },
      kyber: { 1: b64(Signal.KyberPreKeyRecord.new(1, w.now, kem, mine.identity.sign(kem.getPublicKey().serialize())).serialize()) } },
    pins: { [me]: { name: 'Aylin', devices: { 1: { identityKey: mine.cert.identityKey, issued: mine.cert.issued } }, gone: {} } },
    me: { address: me, name: 'Aylin', device: 1, domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: alpha.key, orgName: 'Alpha LLC',
      cert: mine.cert, auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })), identity: b64(mine.identity.serialize()), registrationId: 5 },
  };
  const prekeys = (method, body) => {
    if (method === 'GET') return w.heldAnswer ? w.heldAnswer() : { count: w.held.length, ids: [...w.held], signed: w.signed, kyber: w.signed };
    w.posts.push(structuredClone(body));
    if (w.postAnswer) w.postAnswer(body);
    for (const k of body.preKeys) if (!w.held.includes(k.id) && w.held.length < 200) w.held.push(k.id);
    if (body.signedPreKey) w.signed = body.signedPreKey.id;
    return { count: w.held.length };
  };
  const net = {
    txt: never,
    request: async (method, url, opts = {}) => {
      const u = new URL(url);
      switch (u.pathname) {
        case '/api/v1/session/challenge': return { nonce: 'n' };
        case '/api/v1/session': return { token: 't' };
        case '/api/v1/contacts':
          return { orgs: [{ domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key }], left: [], directory: 1, retention: 0,
            people: Object.entries(devices).map(([address, list]) => ({ address, name: list[0].cert.name, devices: list.map((d) => d.cert) })) };
        case '/api/v1/keys': {
          const address = u.searchParams.get('address');
          const named = u.searchParams.getAll('device').map(Number);
          w.asks.push([address, named]);
          return { bundles: devices[address].filter((d) => !named.length || named.includes(d.cert.device))
            .map((d) => d.bundle(w.bad.has(`${address}.${d.cert.device}`), w.outOfRange.has(`${address}.${d.cert.device}`))) };
        }
        case '/api/v1/prekeys': return prekeys(method, opts.body);
        case '/api/v1/inbox':
          if (!u.searchParams.get('wait')) return { envelopes: [] };
          w.waits++;
          return never();
        case '/api/v1/send':
          w.sends.push(opts.body.envelopes.map((e) => [e.to, e.toDevice]));
          return { ids: [] };
      }
      throw new Error('not asked here: ' + u.pathname);
    },
  };
  const vault = { data, save: async () => { w.saved.push(structuredClone(vault.data)); } };
  w.e = new Engine(vault, net, { appVersion: '0.2.0', log: (s) => w.logged.push(s), clock: () => w.now, ticks: () => w.now });
  w.s = data.signal;
  // kept lists the one-time prekeys the app keeps, as last saved too.
  w.kept = () => {
    const ids = Object.keys(w.s.prekeys).map(Number);
    assert.deepEqual(Object.keys(w.saved.at(-1).signal.prekeys).map(Number), ids, 'not saved');
    return ids;
  };
  w.to = (address) => w.sends.at(-1).filter(([to]) => to === address).map(([, id]) => id);
  return w;
}

test('keys are asked for only for the devices with no session, and one whose keys did not check out waits, twice as long each time', async () => {
  const w = app();
  await w.e.syncContacts();
  w.bad.add(`${nigar}.2`);
  await w.e.sendText(nigar, 'One.');
  // This computer is never named; Nigar's device 2 is left out.
  assert.deepEqual(w.asks, [[nigar, [1, 2, 3]], [me, [2, 3]]]);
  assert.deepEqual([w.to(nigar), w.to(me)], [[1, 3], [2, 3]]);
  assert.ok(w.logged.some((l) => l.startsWith(`a device of ${nigar} has keys that do not check out`)));

  // The device is asked for again, alone, a minute later, then after two,
  // four and so on, at most an hour. Nothing is asked for meanwhile: every
  // other device has a session.
  let n = w.asks.length;
  for (const m of [1, 2, 4, 8, 16, 32, 60, 60]) {
    w.now += m * MIN - 1;
    await w.e.sendText(nigar, 'Not yet.');
    assert.equal(w.asks.length, n, `asked before ${m} minutes`);
    assert.deepEqual(w.to(nigar), [1, 3]);
    w.now += 1;
    await w.e.sendText(nigar, 'Now.');
    assert.deepEqual(w.asks.slice(n), [[nigar, [2]]], `not asked after ${m} minutes`);
    n++;
  }

  // Once its keys check out it has a session, and nothing is asked for again.
  w.bad.delete(`${nigar}.2`);
  w.now += 60 * MIN;
  await w.e.sendText(nigar, 'All three.');
  assert.deepEqual(w.asks.slice(n), [[nigar, [2]]]);
  assert.deepEqual(w.to(nigar), [1, 2, 3]);
  w.now += DAY;
  await w.e.sendText(nigar, 'No keys asked.');
  assert.equal(w.asks.length, n + 1);
  assert.deepEqual([w.to(nigar), w.to(me)], [[1, 2, 3], [2, 3]]);

  // A device that had a session starts again from a minute when it fails.
  delete w.e.vault.data.signal.sessions[`${nigar}.2`];
  w.bad.add(`${nigar}.2`);
  await w.e.sendText(nigar, 'Its session is gone.');
  assert.deepEqual(w.asks.slice(n + 1), [[nigar, [2]]]);
  w.now += MIN;
  await w.e.sendText(nigar, 'A minute later.');
  assert.deepEqual(w.asks.slice(n + 1), [[nigar, [2]], [nigar, [2]]]);
});

test('a post-quantum key out of range starts no session, though its device signed it, and the other devices get the message', async () => {
  const w = app();
  await w.e.syncContacts();
  w.outOfRange.add(`${nigar}.2`);
  await w.e.sendText(nigar, 'One.');
  assert.deepEqual([w.to(nigar), w.to(me)], [[1, 3], [2, 3]]);
  assert.equal(w.e.vault.data.signal.sessions[`${nigar}.2`], undefined);
  assert.deepEqual(w.logged.filter((l) => l.startsWith(`a device of ${nigar} has keys that do not check out`)).length, 1);

  // It is asked for again as any other, and gets what comes once it is good.
  w.outOfRange.clear();
  w.now += MIN;
  await w.e.sendText(nigar, 'Two.');
  assert.deepEqual(w.to(nigar), [1, 2, 3]);
});

test('a device without keys waits as one whose keys did not check out does, and each device waits on its own', async () => {
  const w = app();
  await w.e.syncContacts();
  // The server hands out nothing for Nigar's device 3, as for a device it
  // no longer has.
  const request = w.e.net.request;
  w.e.net.request = async (method, url, opts) => {
    const res = await request(method, url, opts);
    if (new URL(url).searchParams.get('address') === nigar) res.bundles = res.bundles.filter((b) => b.cert.device !== 3);
    return res;
  };
  w.bad.add(`${nigar}.2`);
  await w.e.sendText(nigar, 'One.');
  assert.deepEqual(w.to(nigar), [1]);
  // Device 2 gets good keys; both are asked for after a minute, fail or not.
  w.bad.delete(`${nigar}.2`);
  w.now += MIN;
  await w.e.sendText(nigar, 'Two.');
  assert.deepEqual(w.asks.at(-1), [nigar, [2, 3]]);
  assert.deepEqual(w.to(nigar), [1, 2]);
  // Device 3, still without keys, waits two minutes now.
  w.now += 2 * MIN - 1;
  await w.e.sendText(nigar, 'Three.');
  assert.deepEqual(w.asks.at(-1), [nigar, [2, 3]]);
  w.now += 1;
  await w.e.sendText(nigar, 'Four.');
  assert.deepEqual(w.asks.at(-1), [nigar, [3]]);
});

test('a person not known yet has every device asked for, and a message to one with no device that checks out waits', async () => {
  const w = app();
  w.bad.add(`${nigar}.2`);
  await w.e.sendText(nigar, 'Before the contacts were read.');
  assert.deepEqual(w.asks, [[nigar, []]]);
  assert.deepEqual(w.to(nigar), [1, 3]);
  // The devices are known now, and the one that failed waits.
  await w.e.sendText(nigar, 'Again.');
  assert.equal(w.asks.length, 1);

  const x = app();
  for (const id of [1, 2, 3]) x.bad.add(`${nigar}.${id}`);
  const waiting = async (text) => {
    const id = await x.e.sendText(nigar, text);
    assert.equal(x.e.snapshot().convs[nigar].find((m) => m.id === id).status, 'waiting');
  };
  await waiting('Nobody.');
  // Every device waits now: nothing is asked for within the minute.
  x.now += MIN - 1;
  await waiting('Still nobody.');
  assert.deepEqual(x.asks, [[nigar, []]]);
  x.now += 1;
  await waiting('Asked again.');
  assert.deepEqual(x.asks.at(-1), [nigar, [1, 2, 3]]);
  assert.equal(x.sends.length, 0);
});

test('one-time prekeys the server handed out are forgotten once no message can name them, and only the last 1,000 are kept', async () => {
  const w = app();
  const { s } = w;
  const t0 = w.now;
  await w.e.refreshKeys();
  assert.deepEqual([w.held, w.kept(), s.pendingPreKeys], [range(1, 100), range(1, 100), undefined]);
  assert.ok(Object.values(s.preKeyAt).every((a) => a.made === t0 && a.gone === undefined));

  // 85 are handed out. The app notes when it first sees them gone, and a
  // new batch goes up.
  const t1 = (w.now += MIN);
  w.held.splice(0, 85);
  await w.e.refreshKeys();
  assert.deepEqual([w.held, w.kept()], [range(86, 200), range(1, 200)]);
  for (const id of range(1, 85)) assert.deepEqual(s.preKeyAt[id], { made: t0, gone: t1 });
  assert.deepEqual(s.preKeyAt[86], { made: t0 });
  w.now += DAY;
  await w.e.refreshKeys();
  assert.equal(s.preKeyAt[1].gone, t1);

  // One a restored server holds again is not gone, until it goes again.
  w.held.unshift(85);
  await w.e.refreshKeys();
  assert.deepEqual(s.preKeyAt[85], { made: t0 });
  w.held.shift();
  await w.e.refreshKeys();
  const t2 = w.now;
  assert.deepEqual(s.preKeyAt[85], { made: t0, gone: t2 });

  // They stay as long as a replaced pair does, 63 days, then go.
  w.now = t1 + 63 * DAY;
  await w.e.refreshKeys();
  assert.deepEqual(w.kept(), range(1, 200));
  w.now += 1;
  await w.e.refreshKeys();
  assert.deepEqual(w.kept(), range(85, 200));
  assert.deepEqual(Object.keys(s.preKeyAt).map(Number), range(85, 200));

  // Whoever drains the keys grows the vault no further: of those handed
  // out, the 1,000 last seen go stay. Each round hands out every key held.
  for (let i = 1; i <= 12; i++) {
    w.now += MIN;
    w.held.length = 0;
    await w.e.refreshKeys();
    // At the tenth, 16 of the 116 first seen gone together go: those made
    // first, 85 to 100.
    if (i === 10) assert.deepEqual(w.kept().slice(0, 2), [101, 102]);
  }
  assert.deepEqual(w.kept(), range(301, 1400));
  assert.deepEqual(w.held, range(1301, 1400));
  assert.deepEqual(Object.keys(s.preKeyAt).map(Number), range(301, 1400));
});

test('a vault drained before this change shrinks at once, and a server that names no ids leaves the first made to go first', async () => {
  const w = app();
  const { s } = w;
  const k = Signal.PrivateKey.generate();
  const record = b64(Signal.PreKeyRecord.new(1, k.getPublicKey(), k).serialize());
  for (const id of range(1, 3000)) s.prekeys[id] = record;
  s.nextPreKey = 3001;
  w.held = range(2901, 3000);
  await w.e.refreshKeys();
  // Those the server no longer holds count as handed out now, and of them
  // the 1,000 with the highest ids stay. Enough are held: none are made.
  assert.deepEqual(w.kept(), range(1901, 3000));
  assert.deepEqual([s.preKeyAt[1901], s.preKeyAt[3000]], [{ made: 0, gone: w.now }, { made: 0 }]);
  assert.equal(w.posts.length, 0);

  // A server from before it named its ids tells only how many it holds,
  // and hands out the oldest first: the app keeps the 1,000 made last, with
  // the batch it makes.
  const x = app();
  x.heldAnswer = () => ({ count: 0, signed: 1, kyber: 1 });
  for (let i = 1; i <= 12; i++) {
    x.now += MIN;
    await x.e.refreshKeys();
  }
  assert.deepEqual(x.kept(), range(101, 1200));
  assert.ok(Object.values(x.s.preKeyAt).every((a) => a.gone === undefined));
});

test('ids go up to 2^24 and start again from 1, past those kept or held', async () => {
  const w = app();
  const { s } = w;
  const k = Signal.PrivateKey.generate();
  const two = b64(Signal.PreKeyRecord.new(2, k.getPublicKey(), k).serialize());
  s.prekeys[2] = two;
  s.nextPreKey = LAST - 1;
  // A server holds 4 and 30 more this app no longer keeps: none of them
  // counts, and their ids are not used.
  w.held = [4, ...range(1001, 1030)];
  await w.e.refreshKeys();
  const ids = w.posts.at(-1).preKeys.map((p) => p.id);
  assert.deepEqual(ids.slice(0, 5), [LAST - 1, LAST, 1, 3, 5]);
  assert.equal(ids.length, 100);
  assert.equal(new Set(ids).size, 100);
  assert.equal(s.nextPreKey, ids.at(-1) + 1);
  assert.equal(s.prekeys[2], two);

  // An older app's count, past 2^24 or odd, starts again from 1.
  for (const odd of [LAST + 1, LAST + 100, 0, -3, 1.5, '7', null, undefined]) {
    const x = app();
    x.s.nextPreKey = odd;
    await x.e.refreshKeys();
    assert.deepEqual(x.posts.at(-1).preKeys.slice(0, 2).map((p) => p.id), [1, 2], `from ${odd}`);
    assert.equal(x.s.nextPreKey, 101);
  }
});

test('ids a server names oddly are not believed: nothing is noted handed out', async () => {
  // More than a server holds, none of them this app's.
  const many = range(1001, 1201);
  for (const odd of [[0], [LAST + 1], ['5'], [1.5], [-1], [null], many, null, 5, 'ids', { 0: 1 }]) {
    const w = app();
    await w.e.refreshKeys();
    w.heldAnswer = () => ({ count: 50, ids: odd, signed: 1, kyber: 1 });
    w.now += MIN;
    await w.e.refreshKeys();
    assert.ok(Object.values(w.s.preKeyAt).every((a) => a.gone === undefined), `believed ${JSON.stringify(odd)}`);
    assert.equal(w.posts.length, 1);
  }
  // A list the server could hold is believed.
  const w = app();
  await w.e.refreshKeys();
  w.heldAnswer = () => ({ count: 50, ids: range(51, 100), signed: 1, kyber: 1 });
  await w.e.refreshKeys();
  assert.deepEqual(Object.keys(w.s.preKeyAt).filter((id) => w.s.preKeyAt[id].gone !== undefined).map(Number), range(1, 50));
});

test('a batch the server refused is offered again, and no other made; one whose upload got no answer is never offered again', async () => {
  const w = app();
  const { s } = w;
  w.postAnswer = () => { throw new HttpError(409, 'Refused.'); };
  await assert.rejects(w.e.refreshKeys(), /Refused/);
  const first = w.posts.at(-1).preKeys;
  assert.deepEqual(s.pendingPreKeys, first.map((p) => p.id));
  assert.deepEqual(w.saved.at(-1).signal.pendingPreKeys, s.pendingPreKeys);
  for (let i = 0; i < 3; i++) {
    w.now += MIN;
    await assert.rejects(w.e.refreshKeys(), /Refused/);
    assert.deepEqual(w.posts.at(-1).preKeys, first);
  }
  // Waiting to go up, they are not handed out, and stay.
  assert.deepEqual(w.kept(), range(1, 100));
  assert.ok(first.every((p) => s.preKeyAt[p.id].gone === undefined));
  w.now += 64 * DAY;
  w.postAnswer = null;
  await w.e.refreshKeys();
  assert.deepEqual([w.held, w.kept(), s.pendingPreKeys], [range(1, 100), range(1, 100), undefined]);

  // An upload with no answer, or a server error, may have been taken, and
  // its keys handed out since: the next batch is new, and those count as
  // handed out.
  for (const fail of [() => { throw new Unreachable('connect ECONNRESET'); }, () => { throw new HttpError(503, 'Try again.'); },
    () => { throw new Error('request timed out'); }]) {
    w.held.length = 0;
    w.now += MIN;
    w.postAnswer = fail;
    await assert.rejects(w.e.refreshKeys());
    const lost = w.posts.at(-1).preKeys.map((p) => p.id);
    assert.equal(s.pendingPreKeys, undefined);
    assert.equal(w.saved.at(-1).signal.pendingPreKeys, undefined);
    w.postAnswer = null;
    w.now += MIN;
    await w.e.refreshKeys();
    const next = w.posts.at(-1).preKeys.map((p) => p.id);
    assert.ok(next.every((id) => !lost.includes(id)), 'offered again');
    assert.ok(lost.every((id) => s.preKeyAt[id].gone === w.now));
  }
});

test('the signed pair is replaced even when the top-up fails, and keys not refreshed hold up no mail', async (t) => {
  const w = app();
  const { s } = w;
  w.postAnswer = (body) => {
    if (body.preKeys.length) throw new HttpError(409, 'Refused.');
  };
  w.now += 8 * DAY;
  await assert.rejects(w.e.refreshKeys(), /Refused/);
  assert.deepEqual([s.current, w.signed], [2, 2]);

  // In the loop, the keys failing to refresh still let mail come and go at
  // once, with no wait and no word of a connection problem.
  const was = Engine.STOP_WAIT;
  Engine.STOP_WAIT = 100;
  t.after(() => { Engine.STOP_WAIT = was; });
  w.heldAnswer = () => { throw new HttpError(500, 'Something failed.'); };
  await w.e.start();
  try {
    await until(() => w.waits > 0);
    assert.ok(w.logged.includes('keys not refreshed: Something failed.'), w.logged.join('\n'));
    assert.ok(!w.logged.some((l) => l.startsWith('connection problem')), w.logged.join('\n'));
    assert.equal(w.e.online, true);
  } finally {
    await w.e.stop();
  }
});
