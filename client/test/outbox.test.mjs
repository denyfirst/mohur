// The outbox: what goes out is saved there before its first try, so quitting
// loses nothing; a message that cannot go to one person holds up no one
// else's; the outbox changing during a pass sends nothing twice and nothing
// that was taken out; and a file goes up and comes down outside the serial
// queue, so mail goes on meanwhile. Our server's answers are chosen by the
// test; the people written to have real libsignal keys.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import * as Signal from '@signalapp/libsignal-client';
import { Engine, NotSent } from '../src/core/engine.mjs';
import { HttpError, Unreachable } from '../src/core/net.mjs';
import { b64, sign, ContextDevice, ContextLeft } from '../src/core/proto.mjs';

function org(domain) {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  return { domain, key: b64(publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey };
}

const alpha = org('alpha.example');
const beta = org('beta.example');
const me = 'aylin@alpha.example';
const nigar = 'nigar@alpha.example';
const samir = 'samir@alpha.example';
const kamran = 'kamran@beta.example';
const leyla = 'leyla@beta.example';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// never is an answer that does not come.
const never = () => new Promise(() => {});

async function until(ok, ms = 5000) {
  for (const end = Date.now() + ms; !ok(); await sleep(10)) {
    if (Date.now() > end) throw new Error('timed out');
  }
}

// certify is a device certificate from an organization.
function certify(o, address, name, identity) {
  const c = { address, name, device: 1, identityKey: b64(identity.getPublicKey().serialize()), authKey: b64(crypto.randomBytes(32)), issued: 1001 };
  return { ...c, sig: sign(o.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
}

// person is someone with one device and real keys. Each ask for their keys
// hands out a new signed pair, as a server would; bad ones do not check out.
function person(o, address, name) {
  const identity = Signal.PrivateKey.generate();
  const cert = certify(o, address, name, identity);
  const bundle = (bad = false) => {
    const spk = Signal.PrivateKey.generate().getPublicKey().serialize();
    const kem = Signal.KEMKeyPair.generate().getPublicKey().serialize();
    const signed = bad ? { id: 1, pub: 'AA', sig: 'AA' } : { id: 1, pub: b64(spk), sig: b64(identity.sign(spk)) };
    return { cert, registrationId: 7, signedPreKey: signed, kyberPreKey: { id: 1, pub: b64(kem), sig: b64(identity.sign(kem)) } };
  };
  return { address, name, cert, bundle };
}

const people = { [nigar]: person(alpha, nigar, 'Nigar Quliyeva'), [samir]: person(alpha, samir, 'Samir Əliyev'), [kamran]: person(beta, kamran, 'Kamran Məmmədov'),
  [leyla]: person(beta, leyla, 'Leyla Həsənova') };

// vaultData is Aylin's device 1, joined, with its own signed pair.
function vaultData() {
  const identity = Signal.PrivateKey.generate();
  const own = certify(alpha, me, 'Aylin', identity);
  const auth = crypto.generateKeyPairSync('ed25519');
  const spk = Signal.PrivateKey.generate();
  const kem = Signal.KEMKeyPair.generate();
  const now = Date.now();
  return {
    v: 1, retention: 0, orgs: {}, people: [], read: {}, notices: [], outbox: [], convs: {},
    signal: { sessions: {}, prekeys: {}, kyberUsed: [], nextPreKey: 1,
      signed: { 1: b64(Signal.SignedPreKeyRecord.new(1, now, spk.getPublicKey(), spk, identity.sign(spk.getPublicKey().serialize())).serialize()) },
      kyber: { 1: b64(Signal.KyberPreKeyRecord.new(1, now, kem, identity.sign(kem.getPublicKey().serialize())).serialize()) } },
    pins: { [me]: { name: 'Aylin', devices: { 1: { identityKey: own.identityKey, issued: own.issued } }, gone: {} } },
    me: { address: me, name: 'Aylin', device: 1, domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: alpha.key, orgName: 'Alpha LLC',
      cert: own, auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })), identity: b64(identity.serialize()), registrationId: 5 },
  };
}

// app is an engine on that vault. Our server lists the given people, and
// beta with betaKey; beta's DNS record holds beta's key. A send goes to
// w.send(to, opts), keys to w.keys(address). Every save keeps a copy of
// what was saved, and every successful send is counted by recipient.
function app({ data = vaultData(), listed = [nigar, samir, kamran] } = {}) {
  const w = {
    now: Date.now(), saved: [], logged: [], tries: [], sent: {}, down: false, listed, left: [], retention: 0, betaKey: beta.key,
    keys: (address) => ({ bundles: [people[address].bundle()] }),
    send: () => ({ ids: [] }),
    session: () => ({ token: 't' }),
    inbox: (u) => (u.searchParams.get('wait') ? never() : { envelopes: [] }),
    // A file going up gets this answer, and one coming down that one.
    uploads: [],
    upload: () => ({ id: 'B'.repeat(22) }),
    download: () => { throw new Error('no file here'); },
  };
  const contacts = () => ({
    orgs: [{ domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key }, { domain: 'beta.example', name: 'Beta LLC', key: w.betaKey }],
    people: w.listed.map((a) => ({ address: a, name: people[a].name, devices: [people[a].cert] })),
    left: w.left, directory: 1, retention: w.retention,
  });
  const net = {
    txt: async (name) => (name === '_mohur.beta.example' ? [`v=mohur1 server=mohur.beta.example key=${beta.key}`] : never()),
    request: async (method, url, opts = {}) => {
      const u = new URL(url);
      if (w.down) throw new Unreachable('connect ECONNREFUSED');
      switch (u.pathname) {
        case '/api/v1/session/challenge': return { nonce: 'n' };
        case '/api/v1/session': return w.session();
        case '/api/v1/contacts': return contacts();
        case '/api/v1/keys': return w.keys(u.searchParams.get('address'));
        case '/api/v1/prekeys': return method === 'GET' ? { count: 100, signed: 1, kyber: 1 } : {};
        case '/api/v1/inbox': return w.inbox(u);
        case '/api/v1/send': {
          const to = opts.body.envelopes[0].to;
          w.tries.push(to);
          const res = await w.send(to, opts);
          w.sent[to] = (w.sent[to] || 0) + 1;
          return res;
        }
        case '/api/v1/blobs':
          w.uploads.push(opts.body);
          return w.upload(u.searchParams.get('to'));
      }
      if (method === 'GET' && u.pathname.startsWith('/api/v1/blobs/')) return w.download(u.pathname.slice('/api/v1/blobs/'.length));
      throw new Error('not asked here: ' + u.pathname);
    },
  };
  const vault = { data, save: async () => { w.saved.push(structuredClone(vault.data)); } };
  w.e = new Engine(vault, net, { appVersion: '0.1.6', log: (s) => w.logged.push(s), clock: () => w.now, ticks: () => w.now });
  w.msg = (to, id) => w.e.snapshot().convs[to].find((m) => m.id === id);
  w.status = (to, id) => w.msg(to, id).status;
  w.queued = () => w.e.vault.data.outbox.map((i) => i.to);
  return w;
}

// C22, S30: a pass stopped at the first message that failed for any reason
// but an answer from the server, so a person whose keys did not check out,
// or someone at a partner no longer trusted, held up every message behind.
test('a message that cannot go to one person holds up no one else\'s', { timeout: 20000 }, async () => {
  const w = app();
  await w.e.syncContacts();
  w.down = true;
  const k1 = await w.e.sendText(kamran, 'For Kamran.');
  const n1 = await w.e.sendText(nigar, 'For Nigar.');
  const s1 = await w.e.sendText(samir, 'For Samir.');
  assert.deepEqual([w.status(kamran, k1), w.status(nigar, n1), w.status(samir, s1)], ['waiting', 'waiting', 'waiting']);
  assert.deepEqual(w.queued(), [kamran, nigar, samir]);

  // Beta hands out keys that do not check out: Kamran's waits, and the
  // others go.
  w.down = false;
  w.keys = (address) => ({ bundles: [people[address].bundle(address === kamran)] });
  w.now += 60 * 60000;
  await w.e.flushOutbox();
  assert.deepEqual([w.status(kamran, k1), w.status(nigar, n1), w.status(samir, s1)], ['waiting', 'sent', 'sent']);
  assert.deepEqual(w.queued(), [kamran]);
  assert.ok(w.logged.some((s) => s.startsWith(`a device of ${kamran} has keys that do not check out`)));

  // Beta is no longer trusted: our server gives a new key, which its DNS
  // record does not. Kamran's waits on, as Beta is held with its old key,
  // and what came after it goes.
  w.betaKey = org('beta.example').key;
  await w.e.syncContacts(true);
  assert.equal(w.e.vault.data.orgs['beta.example'].blocked, true);
  w.e.vault.data.outbox.push({ to: nigar, payload: { v: 1, kind: 'text', id: 'after', text: 'After it.', at: Date.now() } });
  w.e.vault.data.convs[nigar].push({ id: 'after', dir: 'out', kind: 'text', text: 'After it.', at: Date.now(), status: 'waiting' });
  w.now += 60 * 60000;
  await w.e.flushOutbox();
  assert.deepEqual([w.status(kamran, k1), w.status(nigar, 'after')], ['waiting', 'sent']);
  assert.deepEqual(w.queued(), [kamran]);
  assert.equal(w.sent[kamran], undefined);

  // A refusal at the first try says why too, cut to a readable length, and
  // leaves nothing in the outbox. A message that went says nothing.
  w.send = () => { throw new HttpError(403, 'That person at Alpha LLC cannot receive messages from you. ' + 'x'.repeat(1000)); };
  // The message keeps it, so the window need not say it a second time.
  await assert.rejects(w.e.sendText(samir, 'Refused.'), (e) => e instanceof NotSent && /cannot receive messages from you/.test(e.message) && e.cause instanceof HttpError);
  const refused = w.e.snapshot().convs[samir].at(-1);
  assert.equal(refused.status, 'failed');
  assert.equal(refused.reason.length, 300);
  assert.match(refused.reason, /^That person at Alpha LLC cannot receive messages from you\. x+$/);
  assert.deepEqual(w.queued(), [kamran]);
  assert.equal(w.msg(samir, s1).reason, undefined);
  await assert.rejects(w.e.sendFile(samir, { name: 'a.txt', type: '', data: Buffer.from('a') }), NotSent);
  assert.deepEqual([w.e.snapshot().convs[samir].at(-1).kind, w.e.snapshot().convs[samir].at(-1).status], ['file', 'failed']);

  // What leaves nothing in the conversation is an error of its own.
  const count = w.e.vault.data.convs[samir].length;
  await assert.rejects(w.e.sendText(samir, 'x'.repeat(20001)), (e) => !(e instanceof NotSent) && /up to 20,000 characters/.test(e.message));
  assert.equal(w.e.vault.data.convs[samir].length, count);

  // A message shown as not sent that a receipt shows arrived after all says
  // no reason, and a reason that is not text is never shown.
  const kept = w.e.vault.data.convs[kamran].find((m) => m.id === k1);
  kept.status = 'delivered';
  assert.equal(w.msg(kamran, k1).reason, undefined);
  Object.assign(kept, { status: 'failed', reason: { text: 'odd' } });
  assert.deepEqual([w.status(kamran, k1), w.msg(kamran, k1).reason], ['failed', undefined]);
});

// C156: a message that waited said only that it did, though our server had
// said why: the partner runs an older Mohur, the clocks differ, or it cannot
// be reached.
test('a message that waits says why, once, until it goes', { timeout: 20000 }, async () => {
  const w = app();
  await w.e.syncContacts();
  let drawn = 0;
  w.e.on('update', () => { drawn++; });
  const older = 'Beta LLC (beta.example) runs an older version of Mohur. Your message waits until its admin updates Mohur.';
  const away = 'beta.example could not be reached. Mohur will try again.';
  const said = () => w.e.snapshot().convs[kamran].map((m) => [m.status, m.reason]);
  const later = async () => { w.now += 60 * 60000; drawn = 0; await w.e.flushOutbox(); return drawn > 0; };
  let no = new HttpError(503, older, { error: older, waits: true });
  w.send = (to) => { if (to === kamran && no) throw no; return { ids: [] }; };
  await w.e.sendText(kamran, 'Bir.');
  assert.deepEqual(said(), [['waiting', older]]);
  // Under the newest of those that wait, not under each.
  await w.e.sendText(kamran, 'İki.');
  assert.deepEqual(said(), [['waiting', undefined], ['waiting', older]]);
  // Nobody else's messages say it, and the vault does not hold it.
  await w.e.sendText(nigar, 'Üç.');
  assert.deepEqual(w.e.snapshot().convs[nigar].map((m) => [m.status, m.reason]), [['sent', undefined]]);
  assert.ok(!JSON.stringify(w.saved.at(-1)).includes('older version'));

  // The next try says what is so now, and the window draws it; the same
  // again draws nothing.
  no = new HttpError(502, away, { error: away, waits: true });
  assert.equal(await later(), true);
  assert.deepEqual(said().at(-1), ['waiting', away]);
  assert.equal(await later(), false);
  // A failure that is not said to be for the message says nothing: a server
  // that restarts, a proxy, or odd words.
  for (const body of [{ error: 'The server is stopping. Try again in a minute.' }, {}, { error: 'x', waits: 'yes' }]) {
    no = new HttpError(503, body.error || 'server answered 503', body);
    await later();
    assert.deepEqual(said().at(-1), ['waiting', undefined], JSON.stringify(body));
  }
  // Long words are cut, and our own server away says it at the top instead.
  no = new HttpError(503, 'y'.repeat(1000), { waits: true });
  await later();
  assert.equal(said().at(-1)[1].length, 300);
  no = new Unreachable('connect ECONNREFUSED');
  await later();
  assert.deepEqual(said().at(-1), ['waiting', undefined]);

  // Removed with something waiting, the app says no such thing.
  no = new HttpError(503, older, { waits: true });
  await later();
  assert.deepEqual(said().at(-1), ['waiting', older]);
  w.e.vault.data.removed = { text: 'Your organization removed this computer.', at: w.now };
  assert.deepEqual(said().at(-1), ['waiting', undefined]);
  delete w.e.vault.data.removed;

  // Gone, both say nothing; one refused after all says that instead.
  no = null;
  await later();
  assert.deepEqual(said(), [['sent', undefined], ['sent', undefined]]);
  no = new HttpError(503, older, { waits: true });
  await w.e.sendText(kamran, 'Dörd.');
  no = new HttpError(403, 'Your organization is not connected with beta.example.');
  await later();
  assert.deepEqual(said().at(-1), ['failed', 'Your organization is not connected with beta.example.']);

  // What this app finds itself is said too: keys that do not check out.
  w.keys = (address) => ({ bundles: [people[address].bundle(true)] });
  await w.e.sendText(samir, 'Beş.');
  assert.deepEqual(w.e.snapshot().convs[samir].map((m) => [m.status, m.reason]),
    [['waiting', 'That person\'s device could not be verified. Mohur will try again.']]);
});

// Each new message begins at five seconds, and a receipt changes nothing: a
// partner that sends mail and takes no receipts would otherwise have this app
// try again all the time.
test('a new message is tried again soon however long others have waited, and a receipt sets no pace', { timeout: 20000 }, async () => {
  const w = app();
  await w.e.syncContacts();
  w.send = () => { throw new HttpError(503, 'Busy.'); };
  await w.e.sendText(kamran, 'Bir.');
  for (let i = 0; i < 9; i++) { w.now += 10 * 60000; await w.e.flushOutbox(); }
  const tries = async (ms) => { const before = w.tries.length; w.now += ms; await w.e.flushOutbox(); return w.tries.length - before; };
  // Ten minutes apart by now.
  assert.deepEqual([await tries(10 * 60000 - 1), await tries(1)], [0, 1]);
  const conv = w.e.vault.data.convs[kamran];
  conv.push({ id: 'in1', dir: 'in', kind: 'text', text: 'Salam.', at: w.now, received: w.now });
  await w.e.markRead(kamran);
  assert.deepEqual(w.e.vault.data.outbox.map((i) => i.payload.kind), ['text', 'read']);
  assert.equal(await tries(5000), 0, 'a receipt had everything tried again');
  await w.e.sendText(samir, 'İki.');
  assert.deepEqual([await tries(4999), await tries(1)], [0, 2]);
});

// What went to someone else had everything that waits tried again, though it
// says nothing of a partner that is away; and so did a note for this person's
// other computers when they have none, which goes nowhere.
test('what goes shortens the wait only of what it shows can go', { timeout: 20000 }, async () => {
  const w = app({ listed: [nigar, samir, kamran, leyla] });
  await w.e.syncContacts();
  let away = new HttpError(503, 'Busy.');
  let no = (to) => to === kamran;
  w.send = (to) => { if (no(to)) throw away; return { ids: [] }; };
  const id = await w.e.sendText(kamran, 'Bir.');
  const tried = async () => { const before = w.tries.length; await w.e.flushOutbox(); return w.tries.length - before; };

  // A colleague, and a note to no one.
  await w.e.sendText(nigar, 'İki.');
  assert.equal(await tried(), 0, 'a message to a colleague');
  w.e.vault.data.convs[nigar].push({ id: 'in1', dir: 'in', kind: 'text', text: 'Salam.', at: w.now, received: w.now });
  no = (to) => to === kamran || to === nigar;
  await w.e.markRead(nigar);
  assert.equal(await tried(), 0, 'a note to no other computer');

  // The same partner answers again: Kamran's is tried now.
  no = (to) => to === kamran;
  await w.e.sendText(leyla, 'Üç.');
  assert.equal(await tried(), 2, 'a message to the same partner');
  no = (to) => to === nigar;
  await w.e.sendText(kamran, 'Dörd.');
  await tried();
  assert.equal(w.status(kamran, id), 'sent');

  // Among colleagues only the same person counts: too much waits for Samir.
  no = (to) => to === nigar || to === samir;
  const beside = await w.e.sendText(samir, 'Beş.');
  no = (to) => to === samir;
  await w.e.sendText(nigar, 'Altı.');
  await tried();
  assert.equal(w.status(samir, beside), 'waiting');
  await w.e.sendText(nigar, 'Yenə.');
  assert.equal(await tried(), 0, 'a message to another colleague');
  no = () => false;
  await w.e.sendText(samir, 'Yeddi.');
  await tried();
  assert.deepEqual([w.status(samir, beside), w.queued()], ['sent', []]);

  // Our own server was away for everyone, so what goes to anyone counts; the
  // note to no one still does not.
  away = new Unreachable('connect ECONNREFUSED');
  no = () => true;
  await w.e.sendText(kamran, 'Səkkiz.');
  w.e.vault.data.convs[nigar].push({ id: 'in2', dir: 'in', kind: 'text', text: 'Hə.', at: w.now, received: w.now });
  await w.e.markRead(nigar);
  assert.equal(await tried(), 0, 'a note to no other computer, with the server away');
  no = () => false;
  await w.e.sendText(samir, 'Doqquz.');
  assert.ok(await tried() > 0);
  assert.deepEqual(w.queued(), []);
});

// While the server does not take this app at all, no message is its own
// problem: each would otherwise be marked not sent, one after another.
test('while the server cannot be reached, or takes this app no more for now, every message waits and the pass stops', { timeout: 20000 }, async () => {
  const cases = [
    ['cannot be reached', (w) => { w.send = () => { throw new Unreachable('socket hang up'); }; }],
    ['too old', (w) => {
      w.send = () => { throw new HttpError(401, 'Sign in again.'); };
      w.session = () => { throw new HttpError(426, 'This app is too old for your organization\'s server. Update Mohur, then open it again.'); };
    }],
    ['not known', (w) => {
      w.send = () => { throw new HttpError(401, 'Sign in again.'); };
      w.session = () => { throw new HttpError(401, 'Your organization\'s server does not know this computer.', { code: 'unknown' }); };
    }],
    ['removed', (w) => {
      w.send = () => { throw new HttpError(401, 'Sign in again.'); };
      w.session = () => { throw new HttpError(410, 'Your organization removed this computer.'); };
    }],
  ];
  for (const [how, set] of cases) {
    const w = app();
    await w.e.syncContacts();
    w.down = true;
    const ids = [await w.e.sendText(nigar, 'One.'), await w.e.sendText(samir, 'Two.'), await w.e.sendText(nigar, 'Three.')];
    w.down = false;
    set(w);
    w.now += 60 * 60000;
    await w.e.flushOutbox();
    assert.deepEqual(w.tries, [nigar], `${how}: the pass went on`);
    assert.deepEqual(ids.map((id, i) => w.status(i === 1 ? samir : nigar, id)), ['waiting', 'waiting', 'waiting'], how);
    assert.deepEqual(w.queued(), [nigar, samir, nigar], how);
    // And a new message waits too, rather than being refused; a removed app
    // takes none.
    if (how === 'removed') await assert.rejects(w.e.sendText(samir, 'Four.'), /removed this computer/);
    else assert.equal(w.status(samir, await w.e.sendText(samir, 'Four.')), 'waiting', how);
  }
});

// C27: a message went into the outbox only once its first try had failed;
// the app quitting during that try left it 'sending', and never sent.
test('a message is saved in the outbox before its first try, so one the app was sending as it quit goes when it starts again', { timeout: 20000 }, async (t) => {
  const was = Engine.STOP_WAIT;
  Engine.STOP_WAIT = 300;
  t.after(() => { Engine.STOP_WAIT = was; });
  const w = app();
  await w.e.syncContacts();
  let kept;
  const keys = w.keys;
  w.keys = (address) => {
    kept = w.saved.at(-1);
    return keys(address);
  };
  w.send = never;
  w.e.sendText(nigar, 'Sent as the app quit.');
  await until(() => w.tries.length === 1);
  assert.deepEqual(kept.outbox.map((i) => [i.to, i.payload.text]), [[nigar, 'Sent as the app quit.']], 'not saved before the first try');
  assert.equal(kept.convs[nigar][0].status, 'sending');

  // The app quits: it waits a moment for the send, then goes.
  const start = Date.now();
  await w.e.stop();
  const took = Date.now() - start;
  assert.ok(took >= 250 && took < 2000, `stop took ${took} ms`);

  // It starts again from what it saved. A message from before the outbox
  // kept those being sent was cut off, and says so.
  const data = structuredClone(w.saved.at(-1));
  data.convs[samir] = [{ id: 'cut', dir: 'out', kind: 'text', text: 'From an older app.', at: Date.now(), status: 'sending' }];
  const again = app({ data });
  let go;
  const gate = new Promise((r) => { go = r; });
  again.send = () => gate.then(() => ({ ids: [] }));
  const id = data.outbox[0].payload.id;
  await again.e.start();
  try {
    assert.equal(again.status(nigar, id), 'waiting');
    assert.equal(again.status(samir, 'cut'), 'failed');
    assert.equal(again.msg(samir, 'cut').reason, 'The app closed while this message was being sent. Send it again.');
    go();
    await until(() => again.status(nigar, id) === 'sent');
    assert.deepEqual([again.sent[nigar], again.queued()], [1, []]);
  } finally {
    await again.e.stop();
  }
});

test('the app, as it quits, lets what it is sending end first', { timeout: 20000 }, async () => {
  const w = app();
  await w.e.syncContacts();
  w.send = () => sleep(200).then(() => ({ ids: [] }));
  const sending = w.e.sendText(nigar, 'Almost gone.');
  await until(() => w.tries.length === 1);
  await w.e.stop();
  // Sent, and saved so, by the time the app goes.
  const last = w.saved.at(-1);
  assert.deepEqual([last.convs[nigar].at(-1).status, last.outbox], ['sent', []]);
  assert.equal(w.status(nigar, await sending), 'sent');
});

// C33, C74: a pass worked through the outbox array it started with, while
// reading the contacts again on the way (devices changed) could put a new
// one in its place. What left the new one still went, and what was sent
// stayed in it, to be sent again.
test('the outbox changing during a pass sends nothing twice, and nothing taken out of it', { timeout: 20000 }, async () => {
  const w = app();
  await w.e.syncContacts();
  w.down = true;
  const n1 = await w.e.sendText(nigar, 'Sent once.');
  // A message older than a week, then one for Samir.
  const old = Date.now() - 8 * 24 * 60 * 60000;
  w.e.vault.data.convs[nigar].push({ id: 'old', dir: 'out', kind: 'text', text: 'Old.', at: old, status: 'waiting' });
  w.e.vault.data.outbox.push({ to: nigar, payload: { v: 1, kind: 'text', id: 'old', text: 'Old.', at: old } });
  const s1 = await w.e.sendText(samir, 'Samir left meanwhile.');
  assert.deepEqual(w.queued(), [nigar, nigar, samir]);

  // Nigar's devices changed: the server refuses the first try, and the
  // contacts read again say Samir left and messages are kept a week.
  w.down = false;
  let first = true;
  w.send = () => {
    if (first) {
      first = false;
      w.left = [{ address: samir, name: 'Samir Əliyev', left: Math.floor(Date.now() / 1000), sig: sign(alpha.privateKey, ContextLeft, samir, 'Samir Əliyev', String(Math.floor(Date.now() / 1000))) }];
      w.listed = [nigar, kamran];
      w.retention = 7;
      throw new HttpError(409, 'That person\'s devices changed. Try again.');
    }
    return { ids: [] };
  };
  w.now += 60 * 60000;
  await w.e.flushOutbox();
  assert.equal(w.status(nigar, n1), 'sent');
  assert.equal(w.status(samir, s1), 'failed');
  assert.equal(w.e.snapshot().convs[nigar].some((m) => m.id === 'old'), false);
  assert.deepEqual(w.queued(), []);
  w.now += 60 * 60000;
  await w.e.flushOutbox();
  assert.deepEqual(w.sent, { [nigar]: 1 });

  // The same at a first try: Kamran leaves while his organization cannot
  // take mail. His message no longer waits, as it is no longer in the
  // outbox, and is not tried again.
  const leftAt = Math.floor(Date.now() / 1000);
  let asked = 0;
  w.send = (to) => {
    if (to === kamran && asked++ === 0) {
      w.left = [{ address: kamran, name: 'Kamran Məmmədov', left: leftAt, sig: sign(beta.privateKey, ContextLeft, kamran, 'Kamran Məmmədov', String(leftAt)) }];
      w.listed = [nigar];
      throw new HttpError(409, 'That person\'s devices changed. Try again.');
    }
    throw new HttpError(503, 'Beta LLC (beta.example) cannot be reached. Mohur will try again.');
  };
  const k1 = await w.e.sendText(kamran, 'Left meanwhile.');
  assert.equal(asked, 1);
  assert.equal(w.status(kamran, k1), 'failed');
  assert.deepEqual(w.queued(), []);
});

// within fails a step that does not end in time, as one held up behind a
// file would.
async function within(ms, step, what) {
  let timer;
  const late = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(`${what} waited more than ${ms} ms`)), ms); });
  try {
    return await Promise.race([step, late]);
  } finally {
    clearTimeout(timer);
  }
}

// gate is an answer that comes when the test lets it.
function gate() {
  let open;
  const g = new Promise((r) => { open = r; });
  return { wait: () => g, open };
}

// sealed is a file as a sender's app puts it on its server.
function sealed(data) {
  const key = crypto.randomBytes(32);
  const iv = crypto.randomBytes(12);
  const c = crypto.createCipheriv('aes-256-gcm', key, iv);
  c.setAAD(Buffer.from('mohur/file/v1'));
  const bytes = Buffer.concat([c.update(data), c.final(), c.getAuthTag()]);
  return { bytes, file: { blob: 'C'.repeat(22), name: 'plan.pdf', type: 'application/pdf', size: data.length, key: b64(key), iv: b64(iv), sha256: b64(crypto.createHash('sha256').update(bytes).digest()) } };
}

// C29: a file went up and came down inside the serial queue, so a slow line
// held every message in and out until it was done.
test('a file goes up outside the queue, so mail comes and goes meanwhile', { timeout: 20000 }, async () => {
  const w = app();
  await w.e.syncContacts();
  const up = gate();
  w.upload = () => up.wait().then(() => ({ id: 'B'.repeat(22) }));
  const data = crypto.randomBytes(5000);
  const sending = w.e.sendFile(nigar, { name: 'contract.pdf', type: 'application/pdf', data });
  await until(() => w.uploads.length === 1);
  assert.equal(w.uploads[0].length, data.length + 16, 'the file goes up sealed');
  // While it goes up, a message goes, and anything queued runs.
  const urgent = await within(2000, w.e.sendText(samir, 'Urgent.'), 'a message');
  assert.equal(w.status(samir, urgent), 'sent');
  await within(500, w.e.serial(async () => {}), 'the queue');
  assert.equal((w.e.vault.data.convs[nigar] || []).length, 0, 'the file was shown before it went up');
  up.open();
  const id = await sending;
  assert.deepEqual([w.msg(nigar, id).kind, w.status(nigar, id), w.sent[nigar]], ['file', 'sent', 1]);
  // A name too long for Windows is cut before its extension.
  const long = await w.e.sendFile(nigar, { name: 'p'.repeat(300) + '.pdf', type: '', data });
  const held = w.e.vault.data.convs[nigar].find((m) => m.id === long).file.name;
  assert.deepEqual([held.length, held.slice(-5)], [255, 'p.pdf']);
});

test('what changed while a file went up is checked again before its message goes', { timeout: 20000 }, async () => {
  // Someone blocked before is not even uploaded to.
  const w = app();
  await w.e.syncContacts();
  await w.e.block(samir);
  await assert.rejects(w.e.sendFile(samir, { name: 'a.txt', type: '', data: Buffer.from('a') }), (e) => !(e instanceof NotSent) && /You blocked this person/.test(e.message));
  assert.equal(w.uploads.length, 0);

  // Someone blocked while it went up gets no message.
  let up = gate();
  w.upload = () => up.wait().then(() => ({ id: 'B'.repeat(22) }));
  let sending = w.e.sendFile(nigar, { name: 'b.txt', type: '', data: Buffer.from('b') });
  await until(() => w.uploads.length === 1);
  await within(2000, w.e.block(nigar), 'blocking');
  up.open();
  await assert.rejects(sending, /You blocked this person/);
  assert.deepEqual([w.e.vault.data.convs[nigar] || [], w.sent[nigar], w.queued()], [[], undefined, []]);

  // An app that set its conversations aside to join again sends nothing
  // from them, and puts nothing in them.
  const x = app();
  await x.e.syncContacts();
  up = gate();
  x.upload = () => up.wait().then(() => ({ id: 'B'.repeat(22) }));
  sending = x.e.sendFile(nigar, { name: 'c.txt', type: '', data: Buffer.from('c') });
  await until(() => x.uploads.length === 1);
  x.e.vault.data.unknown = { text: 'Your organization\'s server does not know this computer.', at: Date.now() };
  await within(2000, x.e.joinAgain(), 'joining again');
  up.open();
  await assert.rejects(sending, /This app is joining again/);
  assert.deepEqual([x.e.vault.data.kept.convs[nigar] || [], x.sent[nigar], x.e.vault.data.kept.outbox], [[], undefined, []]);
});

test('a file comes down outside the queue, and gives nothing once its message went meanwhile', { timeout: 20000 }, async () => {
  const w = app();
  await w.e.syncContacts();
  const data = crypto.randomBytes(5000);
  const { bytes, file } = sealed(data);
  // Received eight days ago: still saveable, but older than a week.
  const at = Date.now() - 8 * 24 * 60 * 60000;
  const put = (e) => { e.vault.data.convs[nigar] = [{ id: 'F'.repeat(22), dir: 'in', kind: 'file', file, at, received: at }]; };
  put(w.e);
  let down = gate();
  w.download = (blob) => (blob === file.blob ? down.wait().then(() => bytes) : never());
  let opening = w.e.openFile(nigar, 'F'.repeat(22));
  // While it comes down, a message goes, and anything queued runs.
  await within(2000, w.e.sendText(samir, 'Meanwhile.'), 'a message');
  await within(500, w.e.serial(async () => {}), 'the queue');
  down.open();
  assert.deepEqual((await opening).data, data);

  // The organization now keeps messages a week: the message goes while its
  // file comes down, and the file is not given.
  down = gate();
  opening = w.e.openFile(nigar, 'F'.repeat(22));
  w.retention = 7;
  await within(2000, w.e.syncContacts(true), 'reading the contacts');
  assert.equal((w.e.vault.data.convs[nigar] || []).length, 0);
  down.open();
  await assert.rejects(opening, /no longer available/);

  // Nor once the app set its conversations aside to join again.
  const x = app();
  await x.e.syncContacts();
  put(x.e);
  down = gate();
  x.download = () => down.wait().then(() => bytes);
  opening = x.e.openFile(nigar, 'F'.repeat(22));
  x.e.vault.data.unknown = { text: 'Your organization\'s server does not know this computer.', at: Date.now() };
  await within(2000, x.e.joinAgain(), 'joining again');
  down.open();
  await assert.rejects(opening, /no longer available/);
});
