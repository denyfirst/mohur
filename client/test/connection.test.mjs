// What the app says, and how often it asks again, when something keeps it
// from its server (C101), and when this computer's clock is off its
// server's. The waits run on Node's mock timers; the server is played by the
// test.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import net from 'node:net';
import { world, alpha, MIN } from '../testing/world.mjs';
import { troubleOf } from '../src/core/engine.mjs';
import { HttpError, Net, Unreachable } from '../src/core/net.mjs';

const SEC = 1000;
const REFUSED = 'This device is no longer part of the organization.';

// settle lets the loop go as far as it can without a timer.
const settle = async () => { for (let i = 0; i < 40; i++) await new Promise((r) => setImmediate(r)); };

// serve plays the server for Aylin's app: answer(path) may give an error to
// throw instead. A long poll waits 45 s, as the server's does, so a loop that
// is connected waits too.
function serve(s, answer) {
  const e = s.A.e;
  const request = e.net.request;
  const asked = [];
  e.net.request = async (method, url, opts) => {
    const u = new URL(url);
    asked.push(u.pathname);
    const no = answer(u.pathname);
    // An answer that never comes.
    if (no === 'never') await new Promise(() => {});
    if (no) throw no;
    if (u.pathname === '/api/v1/inbox' && u.searchParams.get('wait')) await new Promise((r) => setTimeout(r, 45 * SEC));
    return request(method, url, opts);
  };
  return { asked, signIns: () => asked.filter((p) => p === '/api/v1/session').length };
}

async function running(t, s, answer) {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const server = serve(s, answer);
  await s.A.e.start();
  await settle();
  t.after(() => s.A.e.stop());
  return server;
}

// waits checks that the app asks again after each of these many seconds,
// and not a moment sooner.
async function waits(t, server, seconds) {
  for (const n of seconds) {
    const before = server.signIns();
    t.mock.timers.tick(n * SEC - 1);
    await settle();
    assert.equal(server.signIns(), before, `not before ${n} s`);
    t.mock.timers.tick(1);
    await settle();
    assert.equal(server.signIns(), before + 1, `once after ${n} s`);
  }
}

test('a refusal is said with the server\'s words, signs in once a round, and is asked less and less often', async (t) => {
  const s = world();
  const server = await running(t, s, (p) => (p === '/api/v1/session' ? new HttpError(401, REFUSED) : null));
  const snap = s.A.e.snapshot({});
  assert.deepEqual([snap.online, snap.trouble], [false, { kind: 'refused', text: REFUSED }]);
  assert.equal(server.signIns(), 1);
  await waits(t, server, [15, 30, 60, 120, 240, 300, 300]);
  // Nothing else was asked: no keys, no contacts, no mail.
  assert.deepEqual([...new Set(server.asked)].sort(), ['/api/v1/session', '/api/v1/session/challenge']);
  assert.match(s.A.logged.at(-1), /^connection problem \(refused, next try in 300 s\): This device is no longer part/);
});

test('the network, or a server busy, is asked again every 5 seconds, and a refusal after it waits from the start again', async (t) => {
  const s = world();
  let no = new Unreachable('connect ECONNREFUSED', 'ECONNREFUSED');
  const server = await running(t, s, (p) => (p === '/api/v1/session/challenge' ? no : null));
  assert.equal(s.A.e.snapshot({}).trouble.kind, 'network');
  const tries = () => server.asked.filter((p) => p === '/api/v1/session/challenge').length;
  const after = async (ms) => { t.mock.timers.tick(ms); await settle(); return tries(); };
  assert.equal(await after(5 * SEC - 1), 1);
  assert.equal(await after(1), 2);
  no = new HttpError(503, 'Busy.');
  assert.equal(await after(5 * SEC), 3);
  no = new HttpError(401, REFUSED);
  assert.equal(await after(5 * SEC), 4);
  assert.equal(s.A.e.snapshot({}).trouble.kind, 'refused');
  assert.equal(await after(15 * SEC), 5);
  // 30 s now; the network instead passes, and a refusal after it starts at
  // 15 s again.
  no = new Unreachable('socket hang up', 'ECONNRESET');
  assert.equal(await after(30 * SEC), 6);
  no = new HttpError(401, REFUSED);
  assert.equal(await after(5 * SEC), 7);
  assert.equal(await after(15 * SEC - 1), 7);
  assert.equal(await after(1), 8);
});

test('coming back to the window asks again at once after a refusal, at most every 10 seconds, and not after a network failure', async (t) => {
  const s = world();
  let no = new HttpError(401, REFUSED);
  const server = await running(t, s, (p) => (p === '/api/v1/session' ? no : null));
  const e = s.A.e;
  assert.equal(e.retryNow(), false, 'not within 10 s of the last try');
  s.now += 10 * SEC;
  assert.equal(e.retryNow(), true);
  await settle();
  assert.equal(server.signIns(), 2);
  assert.equal(e.retryNow(), false, 'that try began the 10 s again');
  no = new Unreachable('getaddrinfo ENOTFOUND', 'ENOTFOUND');
  s.now += 10 * SEC;
  assert.equal(e.retryNow(), true);
  await settle();
  assert.equal(server.signIns(), 3);
  s.now += 10 * SEC;
  assert.equal(e.retryNow(), false, 'the network passes by itself');
});

test('a server set right ends the trouble and the longer waits', async (t) => {
  const s = world();
  let no = new HttpError(401, REFUSED);
  const server = await running(t, s, (p) => (p === '/api/v1/session' ? no : null));
  const e = s.A.e;
  await waits(t, server, [15, 30]);
  no = null;
  t.mock.timers.tick(60 * SEC);
  await settle();
  const snap = e.snapshot({});
  assert.deepEqual([snap.online, snap.trouble], [true, null]);
  assert.ok(server.asked.includes('/api/v1/inbox'), 'mail is read again');
  // Refused again, as a token runs out: from 15 s once more.
  no = new HttpError(401, REFUSED);
  e.token = null;
  t.mock.timers.tick(45 * SEC);
  await settle();
  assert.equal(e.snapshot({}).trouble.kind, 'refused');
  await waits(t, server, [15]);
  // Started again, the app knows of no trouble until a round says so.
  await e.stop();
  no = 'never';
  await e.start();
  await settle();
  assert.deepEqual([e.online, e.snapshot({}).trouble], [false, null]);
  // And a refusal then waits from 15 s, however long the waits were before.
  await e.stop();
  no = new HttpError(401, REFUSED);
  await e.start();
  await settle();
  assert.equal(e.snapshot({}).trouble.kind, 'refused');
  await waits(t, server, [15]);
});

test('our own organization\'s key changed: nothing is read or sent, the window says so, and it is asked less often', async (t) => {
  const s = world();
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const e = s.A.e;
  const request = e.net.request;
  const asked = [];
  e.net.request = async (method, url, opts) => {
    const path = new URL(url).pathname;
    asked.push(path);
    const r = await request(method, url, opts);
    if (path === '/api/v1/contacts') r.orgs = [{ domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key.replace(/^./, (c) => (c === 'A' ? 'B' : 'A')) }];
    return r;
  };
  await e.start();
  await settle();
  t.after(() => e.stop());
  assert.deepEqual(e.snapshot({}).trouble, { kind: 'key' });
  const reads = () => asked.filter((p) => p === '/api/v1/contacts').length;
  assert.equal(reads(), 1);
  t.mock.timers.tick(15 * SEC - 1);
  await settle();
  assert.equal(reads(), 1);
  t.mock.timers.tick(1);
  await settle();
  assert.equal(reads(), 2);
  assert.ok(!asked.includes('/api/v1/inbox') && !asked.includes('/api/v1/send'), 'no mail read or sent');
});

for (const [why, no] of [['is too old for', new HttpError(426, 'Update Mohur.')], ['does not know', new HttpError(401, 'Not known.', { code: 'unknown' })]]) {
  test(`an app the server ${why} asks again every minute, as before`, async (t) => {
    const s = world();
    const server = await running(t, s, (p) => (p === '/api/v1/session' ? no : null));
    await waits(t, server, [60, 60, 60]);
  });
}

test('a certificate failure is told apart from the network, with this computer\'s date when the date may be wrong', async (t) => {
  const s = world();
  s.A.now = Date.UTC(2028, 0, 25, 9);
  let no = new Unreachable('certificate has expired', 'CERT_HAS_EXPIRED');
  const server = await running(t, s, (p) => (p === '/api/v1/session/challenge' ? no : null));
  assert.deepEqual(s.A.e.snapshot({}).trouble, { kind: 'date', date: Date.UTC(2028, 0, 25, 9) });
  no = new Unreachable('self-signed certificate in certificate chain', 'SELF_SIGNED_CERT_IN_CHAIN');
  s.now += 10 * SEC;
  assert.equal(s.A.e.retryNow(), true);
  await settle();
  assert.deepEqual(s.A.e.snapshot({}).trouble, { kind: 'certificate' });
  assert.equal(server.asked.filter((p) => p === '/api/v1/session/challenge').length, 2);
});

test('what stops a round is sorted by kind, and a refusal keeps at most 300 characters of the server\'s words', () => {
  const kind = (e) => troubleOf(e).kind;
  for (const code of ['CERT_HAS_EXPIRED', 'CERT_NOT_YET_VALID']) assert.equal(kind(new Unreachable('x', code)), 'date', code);
  for (const code of ['SELF_SIGNED_CERT_IN_CHAIN', 'DEPTH_ZERO_SELF_SIGNED_CERT', 'UNABLE_TO_VERIFY_LEAF_SIGNATURE', 'UNABLE_TO_GET_ISSUER_CERT_LOCALLY',
    'UNABLE_TO_GET_ISSUER_CERT', 'ERR_TLS_CERT_ALTNAME_INVALID', 'HOSTNAME_MISMATCH', 'CERT_REVOKED', 'CERT_SIGNATURE_FAILURE', 'CERT_UNTRUSTED', 'INVALID_CA']) {
    assert.equal(kind(new Unreachable('x', code)), 'certificate', code);
  }
  for (const code of ['', 'ECONNREFUSED', 'ECONNRESET', 'ETIMEDOUT', 'ENOTFOUND', 'EAI_AGAIN', 'EPROTO', 'ERR_SSL_WRONG_VERSION_NUMBER', 'XCERT_HAS_EXPIRED']) {
    assert.equal(kind(new Unreachable('x', code)), 'network', code || 'no code');
  }
  for (const status of [500, 502, 503, 504, 408, 425, 429]) assert.equal(kind(new HttpError(status, 'x')), 'network', String(status));
  for (const status of [400, 401, 403, 404, 409, 410, 422, 426]) assert.equal(kind(new HttpError(status, 'x')), 'refused', String(status));
  assert.equal(kind(new Error('anything else')), 'network');
  assert.equal(troubleOf(new HttpError(403, 'W'.repeat(1000))).text, 'W'.repeat(300));
});

test('a request that fails keeps Node\'s code for why', async () => {
  // A server that answers in plain text where TLS was asked for.
  const srv = net.createServer((c) => c.end('HTTP/1.1 200 OK\r\n\r\nplain')).listen(0, '127.0.0.1');
  await new Promise((r) => srv.once('listening', r));
  try {
    await assert.rejects(new Net().request('GET', `https://127.0.0.1:${srv.address().port}/`),
      (e) => e instanceof Unreachable && typeof e.code === 'string' && e.code !== '' && troubleOf(e).kind === 'network');
  } finally {
    srv.close();
  }
  await assert.rejects(new Net().request('GET', 'https://127.0.0.1:1/'), (e) => e instanceof Unreachable && e.code === 'ECONNREFUSED');
});

test('stopping the app ends a wait of minutes at once', async (t) => {
  const s = world();
  await running(t, s, (p) => (p === '/api/v1/session' ? new HttpError(401, REFUSED) : null));
  for (let i = 0; i < 6; i++) { t.mock.timers.tick(5 * MIN); await settle(); }
  let ended = false;
  s.A.e.loop.then(() => { ended = true; });
  await s.A.e.stop();
  await settle();
  assert.ok(ended);
});

test('the window hears when this computer\'s clock is 5 minutes or more off its server\'s, and how far', async () => {
  const s = world();
  const e = s.A.e;
  let told = 0;
  e.on('update', () => { told++; });
  const at = async (off) => { s.date = s.now - off; told = 0; await e.pollOnce(); return [e.snapshot({}).clockOff, told]; };
  assert.deepEqual(await at(5 * MIN - SEC), [0, 0], 'under 5 minutes is not said');
  assert.deepEqual(await at(3 * 60 * MIN), [3 * 60 * MIN, 1]);
  assert.deepEqual(await at(3 * 60 * MIN + SEC), [3 * 60 * MIN + SEC, 0], 'a second more is not told');
  assert.deepEqual(await at(3 * 60 * MIN + 5 * MIN), [3 * 60 * MIN + 5 * MIN, 1], 'five minutes more is');
  assert.deepEqual(await at(-26 * MIN), [-26 * MIN, 1], 'behind');
  assert.deepEqual(await at(-5 * MIN), [-5 * MIN, 1]);
  assert.deepEqual(await at(0), [0, 1], 'set right');
  assert.deepEqual(await at(SEC), [0, 0]);
});
