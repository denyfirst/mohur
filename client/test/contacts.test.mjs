// Reading the contacts holds up no mail: partners' DNS records are looked up
// at once and for a bounded time, outside the engine's serial queue, and a
// read the server does not answer does not stop the app from polling and
// sending. The server's answers are chosen by the test.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import tcp from 'node:net';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { HttpError, Net, Unreachable } from '../src/core/net.mjs';
import { b64, sign, ContextDevice } from '../src/core/proto.mjs';

const own = (o, k) => (Object.hasOwn(o, k) ? o[k] : null);

function org(domain) {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  return { domain, key: b64(publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey };
}

const alpha = org('alpha.example');
const partners = ['beta.example', 'gamma.example', 'delta.example'].map(org);
const me = 'aylin@alpha.example';
const nigar = 'nigar@alpha.example';

function identityKey() {
  const k = crypto.randomBytes(33);
  k[0] = 5;
  return b64(k);
}

function cert(o, address, device, name = 'Nigar Quliyeva') {
  const c = { address, name, device, identityKey: identityKey(), authKey: b64(crypto.randomBytes(32)), issued: 1000 + device };
  return { ...c, sig: sign(o.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
}

const txtOf = (o, key = o.key) => [`v=mohur1 server=mohur.${o.domain} key=${key}`];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// never is a lookup or an answer that does not come, as when packets drop.
const never = () => new Promise(() => {});

// app is an engine signed in as Aylin's device 1. Each request goes to
// answers[path] (a function of method and options), and each DNS lookup to
// dns(domain); both are counted.
function app({ answers = {}, dns = () => never() } = {}) {
  const auth = crypto.generateKeyPairSync('ed25519');
  const own = cert(alpha, me, 1, 'Aylin');
  const data = {
    v: 1, retention: 0, orgs: {}, people: [], read: {}, notices: [], outbox: [], convs: {},
    signal: { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 },
    pins: { [me]: { name: 'Aylin', devices: { 1: { identityKey: own.identityKey, issued: own.issued } }, gone: {} } },
    me: { address: me, name: 'Aylin', device: 1, domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: alpha.key, orgName: 'Alpha LLC',
      cert: own, auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })) },
  };
  const asked = {};
  const looked = {};
  const net = {
    txt: async (name) => {
      const domain = name.replace(/^_mohur\./, '');
      looked[domain] = (looked[domain] || 0) + 1;
      return dns(domain);
    },
    request: async (method, url, opts = {}) => {
      const path = new URL(url).pathname;
      asked[path] = (asked[path] || 0) + 1;
      if (path === '/api/v1/session/challenge') return { nonce: 'n' };
      if (path === '/api/v1/session') return { token: 't' };
      const a = answers[path];
      if (!a) throw new Error('not asked here: ' + path);
      return a(method, opts);
    },
  };
  const logged = [];
  const e = new Engine({ data, save: async () => {} }, net, { appVersion: '0.1.6', log: (s) => logged.push(s) });
  return { e, asked, looked, logged };
}

// contacts is the server's answer: Alpha, the given partners and people.
function contacts(orgs = partners, people = []) {
  return {
    orgs: [{ domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key }, ...orgs.map((o) => ({ domain: o.domain, name: o.domain, key: o.key }))],
    people, left: [], directory: 1, retention: 0,
  };
}

// shorter sets Engine.DNS_WAIT for one test.
function shorter(t, ms) {
  const was = Engine.DNS_WAIT;
  Engine.DNS_WAIT = ms;
  t.after(() => { Engine.DNS_WAIT = was; });
}

// C164: each read waited for each partner's DNS in turn, inside the serial
// queue, so a partner whose DNS hangs held up every message.
test('partners\' DNS is looked up at once, for at most DNS_WAIT, and holds up no message', { timeout: 10000 }, async (t) => {
  shorter(t, 400);
  const [beta, gamma, delta] = partners;
  // None of them was seen before. Our server lists delta with another key
  // than its DNS gives, and beta's DNS does not answer: only gamma, whose
  // DNS gives its key in time, is taken.
  const { e, looked } = app({
    answers: { '/api/v1/contacts': () => contacts([beta, gamma, { ...delta, key: org(delta.domain).key }]) },
    dns: async (domain) => {
      if (domain === beta.domain) return never();
      await sleep(250);
      return txtOf(domain === gamma.domain ? gamma : delta);
    },
  });
  // While the lookups run, the queue is free: something queued now runs
  // before the read ends.
  const start = Date.now();
  let ended = false;
  const read = e.syncContacts().finally(() => { ended = true; });
  await sleep(50);
  await e.serial(async () => {});
  assert.equal(ended, false, 'something queued during the read waited for its end');
  await read;
  const took = Date.now() - start;
  // The read ends with DNS_WAIT, beta still hanging.
  assert.ok(took >= 380 && took < 1500, `the read took ${took} ms`);
  assert.deepEqual(looked, { 'beta.example': 1, 'gamma.example': 1, 'delta.example': 1 });
  assert.deepEqual(Object.keys(e.vault.data.orgs), ['gamma.example']);
  assert.equal(e.orgKey('gamma.example'), gamma.key);
  assert.deepEqual([e.orgKey('beta.example'), e.orgKey('delta.example')], [null, null]);
});

// S42: whoever answers this computer's DNS, as on a café's Wi-Fi, could
// block a partner whose key it held, and every message from it was dropped.
// S34, S44: a partner never seen was taken with whatever key our server gave
// when DNS failed.
test('a key the app holds needs no lookup, and one it does not is taken only when DNS gives it', { timeout: 10000 }, async (t) => {
  shorter(t, 300);
  const [beta, gamma] = partners;
  const other = org('beta.example');
  let server = [beta, gamma];
  let betaDNS = () => txtOf(beta);
  let gammaDNS = () => { throw Object.assign(new Error('queryTxt ESERVFAIL'), { code: 'ESERVFAIL' }); };
  const { e, looked, logged } = app({
    answers: { '/api/v1/contacts': () => contacts(server) },
    dns: async (domain) => (domain === beta.domain ? betaDNS() : gammaDNS()),
  });
  const orgs = () => e.vault.data.orgs;
  let now = 0;
  e.ticks = () => now;

  // Beta's DNS gives its key: taken. Gamma's does not answer: not taken, and
  // looked up again at every read.
  await e.syncContacts();
  assert.equal(e.orgKey('beta.example'), beta.key);
  assert.equal(own(orgs(), 'gamma.example'), null);
  assert.equal(e.orgKey('gamma.example'), null);
  // Past the five minutes a key DNS gave is kept, too.
  now += 5 * 60000;
  await e.syncContacts();
  await e.syncContacts();
  assert.deepEqual(looked, { 'beta.example': 1, 'gamma.example': 3 }, 'a key held is looked up no more');
  assert.deepEqual(logged, ['partner gamma.example: its key is not taken, as DNS did not answer']);

  // Beta's DNS now gives another key, as a spoofed answer would: nothing
  // changes, as it is not even asked.
  betaDNS = () => txtOf(beta, other.key);
  await e.syncContacts();
  assert.deepEqual(orgs()['beta.example'], { name: 'beta.example', key: beta.key, blocked: false });
  assert.equal(looked['beta.example'], 1);

  // Gamma's DNS answers with its key: taken at the next read.
  gammaDNS = () => txtOf(gamma);
  await e.syncContacts();
  assert.equal(e.orgKey('gamma.example'), gamma.key);

  // Our server gives beta a new key that its DNS does not give: beta is held
  // with the old key, says why, and is looked up at every read.
  server = [{ ...beta, key: other.key }, gamma];
  betaDNS = () => txtOf(beta);
  await e.syncContacts();
  await e.syncContacts();
  assert.deepEqual(orgs()['beta.example'], { name: 'beta.example', key: beta.key, blocked: true, unconfirmed: 'record' });
  assert.equal(e.orgKey('beta.example'), null);
  assert.equal(looked['beta.example'], 3);
  betaDNS = () => { throw Object.assign(new Error('queryTxt ETIMEOUT'), { code: 'ETIMEOUT' }); };
  await e.syncContacts();
  assert.equal(orgs()['beta.example'].unconfirmed, 'down');

  // The new key in DNS: taken at once, as the partner set up its server again.
  betaDNS = () => txtOf(other);
  await e.syncContacts();
  assert.deepEqual(orgs()['beta.example'], { name: 'beta.example', key: other.key, blocked: false });
  assert.deepEqual(logged.slice(1), [
    'partner beta.example: its new key is not taken, as its DNS record does not give it',
    'partner beta.example: its new key is not taken, as DNS did not answer',
    'partner beta.example has a new key: what was trusted under the old one was dropped',
  ]);

  // A key DNS gave that is not the one our server gives is looked up again
  // at the next read, kept or not.
  const third = org('beta.example');
  server = [{ ...beta, key: third.key }, gamma];
  await e.syncContacts();
  assert.equal(orgs()['beta.example'].unconfirmed, 'record');
  betaDNS = () => txtOf(third);
  await e.syncContacts();
  assert.equal(e.orgKey('beta.example'), third.key);
  assert.equal(looked['beta.example'], 7);

  // A server that gives back the key held while a partner is held is
  // checked too: that key is trusted no more than a new one.
  server = [{ ...beta, key: org('beta.example').key }, gamma];
  await e.syncContacts();
  now += 5 * 60000;
  server = [{ ...beta, key: third.key }, gamma];
  betaDNS = () => { throw Object.assign(new Error('queryTxt ETIMEOUT'), { code: 'ETIMEOUT' }); };
  await e.syncContacts();
  assert.deepEqual(orgs()['beta.example'], { name: 'beta.example', key: third.key, blocked: true, unconfirmed: 'down' });
  betaDNS = () => txtOf(third);
  await e.syncContacts();
  assert.deepEqual(orgs()['beta.example'], { name: 'beta.example', key: third.key, blocked: false });
  assert.equal(logged.filter((l) => l.includes('has a new key')).length, 2, 'the same key again is no new server');
});

test('a record that gives no key takes nothing, and a partner already held keeps its old key', { timeout: 10000 }, async (t) => {
  shorter(t, 300);
  const [beta, gamma, delta] = partners;
  const gone = (code) => () => { throw Object.assign(new Error('queryTxt ' + code), { code }); };
  const records = {
    'beta.example': () => ['v=mohur1 nonsense'],
    'gamma.example': () => ['v=mohur1 server=mohur.gamma.example key=' + gamma.key, 'v=mohur1 server=x key=y'],
    'delta.example': gone('ENOTFOUND'),
  };
  const { e, looked } = app({ answers: { '/api/v1/contacts': () => contacts([beta, gamma, delta]) }, dns: async (domain) => records[domain]() });
  await e.syncContacts();
  await e.syncContacts();
  assert.deepEqual(looked, { 'beta.example': 2, 'gamma.example': 2, 'delta.example': 2 }, 'looked up again at every read');
  assert.deepEqual(e.vault.data.orgs, {});

  // Each way a record gives no key holds a partner whose key changed, with
  // the old one; only DNS that did not answer is told apart.
  for (const [why, dns] of [['record', () => ['v=mohur1 nonsense']], ['record', gone('ENODATA')], ['record', gone('ENOTFOUND')], ['down', gone('ECONNREFUSED')],
    ['down', () => { throw new Error('no network'); }], ['record', () => 'v=mohur1'], ['record', () => [1, 2]], ['down', never]]) {
    const old = org('beta.example');
    e.vault.data.orgs['beta.example'] = { name: 'Beta', key: old.key, blocked: false };
    records['beta.example'] = dns;
    await e.syncContacts();
    assert.deepEqual(e.vault.data.orgs['beta.example'], { name: 'beta.example', key: old.key, blocked: true, unconfirmed: why }, String(dns));
  }
});

test('the list is read as it should be, whatever else it holds', { timeout: 10000 }, async (t) => {
  shorter(t, 300);
  const [beta] = partners;
  const odd = [null, 7, 'beta.example', { domain: '__proto__', key: beta.key }, { domain: 'constructor', key: beta.key }, { domain: 'BETA.example', key: beta.key },
    { domain: 'beta.example' }, { domain: 'beta.example', key: 5 }, { domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key }];
  const { e, looked } = app({
    answers: { '/api/v1/contacts': () => ({ ...contacts([beta]), orgs: [...odd, ...contacts([beta]).orgs, { domain: 'beta.example', name: 'Second', key: org('beta.example').key }] }) },
    dns: async () => txtOf(beta),
  });
  await e.syncContacts();
  assert.deepEqual(looked, { 'beta.example': 1 });
  assert.deepEqual(Object.keys(e.vault.data.orgs), ['beta.example']);
  assert.equal(e.orgKey('beta.example'), beta.key, 'the first listing of a domain counts');
  assert.equal(Object.getPrototypeOf(e.vault.data.orgs), Object.prototype);
  assert.equal(e.orgKey('constructor'), null);
});

test('a lookup that runs is not started again, and its late answer is kept', { timeout: 10000 }, async (t) => {
  shorter(t, 300);
  const [beta] = partners;
  let answer;
  const late = new Promise((r) => { answer = r; });
  const { e, looked } = app({ answers: { '/api/v1/contacts': () => contacts([beta]) }, dns: () => late });
  await e.syncContacts();
  await e.syncContacts();
  assert.equal(looked['beta.example'], 1, 'a second read joins the lookup that runs');
  answer(txtOf(beta));
  await sleep(10);
  // The late answer is kept: the next read needs no lookup, and does not
  // wait for one, which would take all of DNS_WAIT.
  e.net.txt = async () => { looked.again = true; return never(); };
  Engine.DNS_WAIT = 5000;
  const start = Date.now();
  await e.syncContacts();
  assert.ok(Date.now() - start < 4000, 'the read waited for DNS');
  assert.equal(looked.again, undefined);
  assert.equal(e.vault.data.orgs['beta.example'].blocked, false);
});

// A list from a server whose key for a partner this app does not take
// neither drops nor adds a device of its people.
test('the people of a partner held are left as they were', { timeout: 10000 }, async (t) => {
  shorter(t, 100);
  const [beta] = partners;
  const kamran = 'kamran@beta.example';
  const one = cert(beta, kamran, 1, 'Kamran');
  const other = org('beta.example');
  let listed = { key: beta.key, devices: [one] };
  const { e } = app({
    answers: { '/api/v1/contacts': () => contacts([{ ...beta, key: listed.key }], listed.devices ? [{ address: kamran, name: 'Kamran', devices: listed.devices }] : []) },
    dns: async () => txtOf(beta),
  });
  await e.syncContacts();
  assert.deepEqual(Object.keys(e.vault.data.pins[kamran].devices), ['1']);
  const pins = structuredClone(e.vault.data.pins);
  listed = { key: other.key, devices: [cert(other, kamran, 2, 'Kamran')] };
  await e.syncContacts();
  assert.equal(e.vault.data.orgs['beta.example'].blocked, true);
  assert.deepEqual(e.vault.data.pins, pins);
  assert.deepEqual(e.vault.data.people, []);
  // Nor does one that leaves them out drop them, as it would anyone else's
  // the app holds nothing of (S50).
  listed = { key: other.key };
  await e.syncContacts();
  assert.deepEqual(e.vault.data.pins, pins);
});

// C63: the people of a partner whose key is not confirmed are not listed, and
// only the log said so.
test('the window is told which partners are held and why, until their key is confirmed or they are left out', { timeout: 10000 }, async (t) => {
  shorter(t, 100);
  const [beta, gamma] = partners;
  const kamran = 'kamran@beta.example';
  const people = [{ address: kamran, name: 'Kamran', devices: [cert(beta, kamran, 1, 'Kamran')] }];
  let list = contacts([beta], people);
  let records = {};
  const { e } = app({
    answers: { '/api/v1/contacts': () => list },
    dns: async (domain) => { if (records[domain]) return records[domain]; throw Object.assign(new Error('queryTxt ETIMEOUT'), { code: 'ETIMEOUT' }); },
  });
  const held = () => e.snapshot().heldPartners;
  const listed = () => e.snapshot().people.map((p) => p.address);
  assert.deepEqual(held(), []);
  // One never seen, while DNS does not answer, then while its record gives
  // another key: no trace of it is kept.
  await e.syncContacts();
  assert.deepEqual([held(), listed()], [[{ domain: 'beta.example', name: 'beta.example', why: 'down', seen: false }], []]);
  records = { 'beta.example': txtOf({ ...beta, key: org('beta.example').key }) };
  await e.syncContacts();
  assert.deepEqual(held(), [{ domain: 'beta.example', name: 'beta.example', why: 'record', seen: false }]);
  assert.deepEqual(e.vault.data.orgs, {});
  records = { 'beta.example': txtOf(beta) };
  await e.syncContacts();
  assert.deepEqual([held(), listed()], [[], [kamran]]);

  // Then it has a new key.
  const again = org('beta.example');
  list = contacts([again, gamma], [{ address: kamran, name: 'Kamran', devices: [cert(again, kamran, 2, 'Kamran')] }]);
  list.orgs.find((o) => o.domain === 'beta.example').name = 'Beta LLC';
  await e.syncContacts();
  const both = [{ domain: 'beta.example', name: 'Beta LLC', why: 'record', seen: true }, { domain: 'gamma.example', name: 'gamma.example', why: 'down', seen: false }];
  assert.deepEqual([held(), listed()], [both, []]);
  records = {};
  await e.syncContacts();
  assert.deepEqual(held().map((h) => h.why), ['down', 'down']);
  // Opened again without a connection, the app still says so of the one it
  // trusted; the other is known once a list is read.
  const reopened = app({ answers: { '/api/v1/contacts': () => list }, dns: async () => [] }).e;
  reopened.vault.data.orgs = structuredClone(e.vault.data.orgs);
  assert.deepEqual(reopened.snapshot().heldPartners, [{ ...both[0], why: 'down' }]);

  // A name that is none is shown as the domain.
  const named = list;
  list = { ...list, orgs: list.orgs.map((o) => ({ ...o, name: o.domain === 'gamma.example' ? 7 : undefined })) };
  await e.syncContacts();
  assert.deepEqual(held().map((h) => h.name), ['beta.example', 'gamma.example']);
  list = named;
  // A partner the list leaves out is not connected, which is another thing.
  list = contacts([gamma]);
  await e.syncContacts();
  assert.deepEqual(held().map((h) => h.domain), ['gamma.example']);
  // A removed app has no list to say it of.
  e.vault.data.removed = { text: 'Removed.' };
  assert.deepEqual(held(), []);
});

// S42: messages from a partner whose key is not confirmed wait in the vault;
// what waits is bounded, and each dropped says so in its conversation.
test('what waits to be checked is bounded: 500 messages, 4 MiB, 30 days', { timeout: 30000 }, async (t) => {
  shorter(t, 100);
  const [beta] = partners;
  const kamran = 'kamran@beta.example';
  const from = cert(beta, kamran, 1, 'Kamran Əliyev');
  const env = (body = 'AA', id = crypto.randomUUID()) => ({ id, from: kamran, fromDevice: 1, fromCert: from, type: 2, body });
  const timedOut = () => { throw Object.assign(new Error('queryTxt ETIMEOUT'), { code: 'ETIMEOUT' }); };
  const fresh = async () => {
    let inbox = [];
    const acked = [];
    const r = app({
      answers: {
        '/api/v1/contacts': () => contacts([beta]),
        '/api/v1/inbox': () => ({ envelopes: inbox.splice(0), directory: 1 }),
        '/api/v1/inbox/ack': (method, opts) => { acked.push(...opts.body.ids); return {}; },
      },
      dns: timedOut,
    });
    await r.e.syncContacts();
    r.receive = (envs) => { inbox = [...envs]; return r.e.pollOnce(); };
    r.lines = () => (r.e.vault.data.convs[kamran] || []).map((m) => m.text);
    r.acked = acked;
    return r;
  };
  const tooMany = 'A message could not be checked, as too many others wait to be, and was dropped.';

  // Messages from two people there, in one batch, read the list once.
  let r = await fresh();
  const reads = r.asked['/api/v1/contacts'];
  await r.receive([env(), { ...env(), from: 'leyla@beta.example', fromCert: cert(beta, 'leyla@beta.example', 1, 'Leyla') }, env()]);
  assert.deepEqual([r.e.vault.data.waiting.length, r.asked['/api/v1/contacts'] - reads], [3, 1]);

  // 500 wait; the one after them is dropped, and all are acknowledged.
  r = await fresh();
  const first = Array.from({ length: 501 }, () => env());
  await r.receive(first);
  assert.equal(r.e.vault.data.waiting.length, 500);
  assert.deepEqual(r.lines(), [tooMany]);
  assert.equal(r.acked.length, 501);
  // One that comes again, as after a lost acknowledgement, is kept once.
  await r.receive([env('AA', first[0].id)]);
  assert.equal(r.e.vault.data.waiting.length, 500);
  assert.deepEqual(r.lines(), [tooMany]);

  // 4 MiB of them in all.
  r = await fresh();
  await r.receive([env('A'.repeat(1.5 * 2 ** 20)), env('B'.repeat(1.5 * 2 ** 20)), env('C'.repeat(1.5 * 2 ** 20))]);
  assert.deepEqual(r.e.vault.data.waiting.map((w) => w.env.body[0]), ['A', 'B']);
  assert.deepEqual(r.lines(), [tooMany]);

  // 30 days: what waited longer goes at the next read, with a line; the rest
  // waits on.
  r.e.vault.data.waiting[0].received -= 30 * 86400000 + 1;
  await r.e.syncContacts();
  assert.deepEqual(r.e.vault.data.waiting.map((w) => w.env.body[0]), ['B']);
  assert.deepEqual(r.lines(), [tooMany, 'A message waited 30 days for its sender to be checked, and was dropped.']);

  // Whatever the vault holds there stops nothing.
  for (const odd of ['odd', 7, [null, 3, { env: null }, { env: 'x' }]]) {
    r = await fresh();
    r.e.vault.data.waiting = odd;
    await r.e.syncContacts();
    await r.receive([env()]);
    assert.equal(r.e.vault.data.waiting.filter((w) => w && w.env && w.env.from === kamran).length, 1, String(odd));
    await r.e.syncContacts();
  }
});

// C74: the read at start and after joining ran outside the queue and could
// change the outbox while a flush was sending from it.
test('a list read outside the queue is applied only when the queue is free', { timeout: 10000 }, async () => {
  const one = cert(alpha, nigar, 1);
  const { e } = app({ answers: { '/api/v1/contacts': () => contacts([], [{ address: nigar, name: 'Nigar Quliyeva', devices: [one] }]) } });
  let release;
  const held = e.serial(() => new Promise((r) => { release = r; }));
  const read = e.syncContacts();
  await sleep(50);
  assert.deepEqual(e.vault.data.people, [], 'applied while the queue was busy');
  release();
  await held;
  await read;
  assert.deepEqual(e.vault.data.people.map((p) => p.address), [nigar]);
});

test('a list read before the one applied last is not applied after it', { timeout: 10000 }, async () => {
  const one = cert(alpha, nigar, 1);
  const two = cert(alpha, nigar, 2);
  let n = 0;
  const { e } = app({
    answers: {
      '/api/v1/contacts': async () => {
        // The first answer is the older list and comes last.
        if (++n === 1) {
          await sleep(200);
          return contacts([], [{ address: nigar, name: 'Nigar Quliyeva', devices: [one] }]);
        }
        return contacts([], [{ address: nigar, name: 'Nigar Quliyeva', devices: [one, two] }]);
      },
    },
  });
  const older = e.syncContacts();
  await sleep(20);
  await e.syncContacts();
  await older;
  assert.deepEqual(Object.keys(e.vault.data.pins[nigar].devices).map(Number), [1, 2]);
  assert.deepEqual(e.vault.data.pins[nigar].gone, {});
});

// The loop of an engine whose contacts read never ends well: answers[path]
// for the rest. It runs for ms, then stops.
async function runLoop(contactsAnswer, ms) {
  const r = app({
    answers: {
      '/api/v1/contacts': contactsAnswer,
      '/api/v1/inbox': async () => { await sleep(40); return { envelopes: [], directory: 1 }; },
    },
  });
  // The keys are not what these tests are about.
  r.e.refreshKeys = async () => {};
  let flushes = 0;
  const flush = r.e.flushOutbox.bind(r.e);
  r.e.flushOutbox = () => { flushes++; return flush(); };
  await r.e.start();
  await sleep(ms);
  await r.e.stop();
  await r.e.loop;
  return { ...r, flushes };
}

// C24: a contacts read that failed or took longer than the app waits kept
// the app from polling its mail and from sending.
test('mail is polled and sent while the contacts cannot be read, which are tried again after 15 seconds', { timeout: 20000 }, async () => {
  for (const failure of [() => { throw new Unreachable('request timed out'); }, () => { throw new HttpError(503, 'Busy.'); }]) {
    const { asked, flushes, logged, e } = await runLoop(failure, 600);
    assert.equal(asked['/api/v1/contacts'], 1, 'read again before 15 seconds');
    assert.ok(asked['/api/v1/inbox'] >= 3, `inbox polled ${asked['/api/v1/inbox']} times`);
    assert.ok(flushes >= 1, 'the outbox was not flushed');
    assert.equal(e.online, true);
    assert.match(logged[0], /^contacts not read: (request timed out|Busy\.)$/);
  }
});

test('what the app refuses in the contacts still stops the round', { timeout: 20000 }, async () => {
  const swapped = () => ({ ...contacts([]), orgs: [{ domain: 'alpha.example', name: 'Alpha LLC', key: org('alpha.example').key }] });
  const { asked, flushes, logged, e } = await runLoop(swapped, 300);
  assert.equal(asked['/api/v1/inbox'] || 0, 0);
  assert.equal(flushes, 0);
  assert.equal(e.online, false);
  assert.match(logged[0], /^connection problem \(key, next try in 15 s\): Your organization's key changed\. Ask your admin\.$/);
});

// C41: an approval or removal the server made was shown as failed when only
// the contacts read after it failed.
test('adding and removing a computer succeed once the server did it, even if the read after fails', { timeout: 10000 }, async () => {
  const ik = identityKey();
  const ak = b64(crypto.randomBytes(32));
  const { e, asked, logged } = app({
    answers: {
      '/api/v1/devices/link': (method) => (method === 'POST'
        ? { code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', link: 'l1', expires: 9 }
        : { link: 'l1', expires: 9, asked: { label: 'DESKTOP', identityKey: ik, authKey: ak } }),
      '/api/v1/devices/link/approve': () => ({ device: 2 }),
      '/api/v1/devices/remove': () => ({}),
      '/api/v1/contacts': () => { throw new Unreachable('request timed out'); },
    },
  });
  await e.showCode();
  assert.equal((await e.codeAnswered()).state, 'asked');
  assert.deepEqual(await e.approveCode(), { device: 2 });
  await e.removeDevice(2);
  assert.equal(asked['/api/v1/devices/remove'], 1);
  assert.equal(asked['/api/v1/contacts'], 2);
  assert.deepEqual(logged, ['contacts not read after adding a computer: request timed out', 'contacts not read after removing a device: request timed out']);
});

// The app tells a request that got no answer from one its server refused:
// only the first lets mail go on while the contacts cannot be read.
test('a request that gets no answer is Unreachable, with its reason', { timeout: 10000 }, async (t) => {
  const net = new Net();
  // Nothing listens on this port: refused.
  const closed = net.request('GET', 'https://127.0.0.1:9/', { timeout: 2000 });
  await assert.rejects(closed, (e) => e instanceof Unreachable && !(e instanceof HttpError) && /ECONNREFUSED|connect/.test(e.message));
  // A server that takes the connection and never answers: out of time.
  const silent = tcp.createServer(() => {});
  await new Promise((r) => silent.listen(0, '127.0.0.1', r));
  t.after(() => silent.close());
  const port = silent.address().port;
  await assert.rejects(net.request('GET', `https://127.0.0.1:${port}/`, { timeout: 300 }), (e) => e instanceof Unreachable && e.message === 'request timed out');
});
