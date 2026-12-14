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
  // Our server lists delta with another key than its DNS gives: only the
  // DNS answer, in time, blocks it.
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
  const read = e.syncContacts();
  await sleep(50);
  await e.serial(async () => {});
  const queued = Date.now() - start;
  await read;
  const took = Date.now() - start;
  assert.ok(queued < 200, `something queued during the read ran after ${queued} ms`);
  // The read ends with DNS_WAIT, beta still hanging.
  assert.ok(took >= 380 && took < 1500, `the read took ${took} ms`);
  assert.deepEqual(looked, { 'beta.example': 1, 'gamma.example': 1, 'delta.example': 1 });
  const orgs = e.vault.data.orgs;
  assert.deepEqual([orgs['beta.example'].blocked, orgs['gamma.example'].blocked, orgs['delta.example'].blocked], [false, false, true]);
});

test('a DNS key is kept for five minutes while it agrees or the lookup failed, and one that differs is looked up at every read', { timeout: 10000 }, async (t) => {
  shorter(t, 300);
  const [beta, gamma] = partners;
  const other = org('beta.example');
  let server = [beta, gamma];
  let betaDNS = beta.key;
  let gammaDNS = () => { throw new Error('SERVFAIL'); };
  const { e, looked } = app({
    answers: { '/api/v1/contacts': () => contacts(server) },
    dns: async (domain) => (domain === beta.domain ? txtOf(beta, betaDNS) : gammaDNS()),
  });
  const realNow = Date.now;
  let now = realNow();
  Date.now = () => now;
  t.after(() => { Date.now = realNow; });
  const blocked = (d) => e.vault.data.orgs[d].blocked;

  await e.syncContacts();
  await e.syncContacts();
  assert.deepEqual(looked, { 'beta.example': 1, 'gamma.example': 1 }, 'kept for the second read');
  assert.equal(blocked('beta.example'), false);
  assert.equal(blocked('gamma.example'), false, 'a failed lookup falls back to the key known');

  // Our server gives another key for beta than its DNS: blocked, and looked
  // up again at every read until they agree.
  server = [{ ...beta, key: other.key }, gamma];
  await e.syncContacts();
  assert.equal(blocked('beta.example'), true);
  await e.syncContacts();
  assert.equal(looked['beta.example'], 3);
  betaDNS = other.key;
  await e.syncContacts();
  assert.equal(looked['beta.example'], 4);
  assert.equal(blocked('beta.example'), false, 'the new key in DNS is seen at once');
  assert.equal(e.vault.data.orgs['beta.example'].key, other.key);

  // Gamma's failed lookup is not tried again for five minutes.
  assert.equal(looked['gamma.example'], 1);
  now += 5 * 60000 - 1000;
  await e.syncContacts();
  assert.equal(looked['gamma.example'], 1);
  assert.equal(looked['beta.example'], 4, 'an agreeing key is kept as long');
  now += 1000;
  gammaDNS = () => txtOf(gamma);
  await e.syncContacts();
  assert.deepEqual(looked, { 'beta.example': 5, 'gamma.example': 2 });

  // A server that changes gamma's key is caught even while the DNS key is
  // kept: the kept key is the DNS one, not the server's.
  server = [{ ...beta, key: other.key }, { ...gamma, key: org('gamma.example').key }];
  await e.syncContacts();
  assert.equal(blocked('gamma.example'), true);
});

test('a record that does not read as one is a failed lookup, and stops nothing', { timeout: 10000 }, async (t) => {
  shorter(t, 300);
  const [beta, gamma] = partners;
  const records = { 'beta.example': ['v=mohur1 nonsense'], 'gamma.example': ['v=mohur1 server=mohur.gamma.example key=' + gamma.key, 'v=mohur1 server=x key=y'] };
  const { e, looked } = app({ answers: { '/api/v1/contacts': () => contacts([beta, gamma]) }, dns: async (domain) => records[domain] });
  await e.syncContacts();
  await e.syncContacts();
  assert.deepEqual(looked, { 'beta.example': 1, 'gamma.example': 1 }, 'kept as failed lookups');
  assert.deepEqual([e.vault.data.orgs['beta.example'].blocked, e.vault.data.orgs['gamma.example'].blocked], [false, false]);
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
  // wait for one.
  e.net.txt = async () => { looked.again = true; return never(); };
  const start = Date.now();
  await e.syncContacts();
  assert.ok(Date.now() - start < 250, 'the read waited for DNS');
  assert.equal(looked.again, undefined);
  assert.equal(e.vault.data.orgs['beta.example'].blocked, false);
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
  assert.match(logged[0], /^connection problem: Your organization's key changed\. Ask your admin\.$/);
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
