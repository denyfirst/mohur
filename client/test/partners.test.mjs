// A partner that set up its server again: Beta's new server has a new key,
// which its DNS record and Alpha's server both give, and Kamran joins it
// again as device 1 with new keys. Aylin's app at Alpha and Kamran's at Beta
// have real keys and write to each other through servers the test plays.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import * as Signal from '@signalapp/libsignal-client';
import { Engine, NotSent } from '../src/core/engine.mjs';
import { HttpError, Unreachable } from '../src/core/net.mjs';
import { b64, sign, ContextDevice, ContextLeft } from '../src/core/proto.mjs';

const aylin = 'aylin@alpha.example';
const kamran = 'kamran@beta.example';
const leyla = 'leyla@beta.example';
const nigar = 'nigar@alpha.example';
const never = () => new Promise(() => {});

function org(domain, name) {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  return { domain, name, key: b64(publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey };
}

function certify(o, address, name, identityKey, id = 1) {
  const c = { address, name, device: id, identityKey, authKey: b64(crypto.randomBytes(32)), issued: 1001 };
  return { ...c, sig: sign(o.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
}

// device is a joined app's vault for address at o: device 1, or id, with real
// keys and its own signed pair, and the keys its server hands out for it.
function device(o, address, name, id = 1) {
  const identity = Signal.PrivateKey.generate();
  const cert = certify(o, address, name, b64(identity.getPublicKey().serialize()), id);
  const auth = crypto.generateKeyPairSync('ed25519');
  const spk = Signal.PrivateKey.generate();
  const kem = Signal.KEMKeyPair.generate();
  const spkSig = identity.sign(spk.getPublicKey().serialize());
  const kemSig = identity.sign(kem.getPublicKey().serialize());
  const now = Date.now();
  const data = {
    v: 1, retention: 0, orgs: {}, people: [], read: {}, notices: [], outbox: [], convs: {},
    signal: { sessions: {}, prekeys: {}, kyberUsed: [], nextPreKey: 1,
      signed: { 1: b64(Signal.SignedPreKeyRecord.new(1, now, spk.getPublicKey(), spk, spkSig).serialize()) },
      kyber: { 1: b64(Signal.KyberPreKeyRecord.new(1, now, kem, kemSig).serialize()) } },
    pins: { [address]: { name, devices: { [id]: { identityKey: cert.identityKey, issued: cert.issued } }, gone: {} } },
    me: { address, name, device: id, domain: o.domain, server: 'mohur.' + o.domain, orgKey: o.key, orgName: o.name,
      cert, auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })), identity: b64(identity.serialize()), registrationId: 5 },
  };
  const bundle = { cert, registrationId: 5, signedPreKey: { id: 1, pub: b64(spk.getPublicKey().serialize()), sig: b64(spkSig) },
    kyberPreKey: { id: 1, pub: b64(kem.getPublicKey().serialize()), sig: b64(kemSig) } };
  return { org: o, address, name, cert, data, bundle };
}

// world is Alpha with Aylin and Beta with Kamran, each with an app.
function world() {
  const s = { alpha: org('alpha.example', 'Alpha LLC'), beta: org('beta.example', 'Beta LLC') };
  s.aylin = device(s.alpha, aylin, 'Aylin Məmmədova');
  s.kamran = device(s.beta, kamran, 'Kamran Əliyev');
  s.A = app(s, s.aylin, () => s.beta, () => [s.aylin.cert, s.kamran.cert]);
  s.K = app(s, s.kamran, () => s.alpha, () => [s.kamran.cert, s.aylin.cert]);
  s.app = (address) => (address === aylin ? s.A : s.K);
  // rebuild sets Beta's server up again: a new key, which its DNS record
  // gives and Alpha's admin accepted, and Kamran joined again as device 1
  // with new keys, in a new app. The old app keeps what it had.
  s.rebuild = () => {
    s.old = { beta: s.beta, kamran: s.kamran, K: s.K };
    s.beta = org('beta.example', 'Beta LLC');
    s.kamran = device(s.beta, kamran, 'Kamran Əliyev');
    s.K = app(s, s.kamran, () => s.alpha, () => [s.kamran.cert, s.aylin.cert]);
  };
  return s;
}

// app is an engine on dev's vault. Its server lists dev's organization, the
// other one with the key in w.partnerKey (the other's own key by default)
// unless w.off, and the people with w.certs(); the other organization's DNS record gives
// w.dnsKey (its own key by default; null fails), and counts its lookups in
// w.looked; w.contactsDown makes the list go unanswered. What it sends passes
// w.answer, then reaches the app of who it is for, as from dev.
function app(s, dev, other, certs) {
  const w = { dev, certs, inbox: [], sent: 0, logged: [], left: [], looked: 0, answer: () => {} };
  const keyOf = (o) => (w.partnerKey !== undefined ? w.partnerKey : o.key);
  const net = {
    txt: async (name) => {
      w.looked++;
      if (name !== '_mohur.' + other().domain) return never();
      const key = w.dnsKey !== undefined ? w.dnsKey : other().key;
      if (key === null) throw new Error('no answer');
      return [`v=mohur1 server=mohur.${other().domain} key=${key}`];
    },
    request: async (method, url, opts = {}) => {
      const u = new URL(url);
      switch (u.pathname) {
        case '/api/v1/session/challenge': return { nonce: 'n' };
        case '/api/v1/session': return { token: 't' };
        case '/api/v1/contacts':
          if (w.contactsDown) throw new Unreachable('request timed out');
          return {
          orgs: [{ domain: dev.org.domain, name: dev.org.name, key: dev.org.key }, ...(w.off ? [] : [{ domain: other().domain, name: other().name, key: keyOf(other()) }])],
          people: w.certs().map((c) => ({ address: c.address, name: c.name, devices: [c] })),
          left: w.left, directory: 1, retention: 0,
        };
        case '/api/v1/keys': {
          const address = u.searchParams.get('address');
          return { bundles: address === dev.address ? [] : [address === aylin ? s.aylin.bundle : s.kamran.bundle] };
        }
        case '/api/v1/send': {
          await w.answer(opts.body);
          for (const env of opts.body.envelopes) {
            s.app(env.to).inbox.push({ id: crypto.randomUUID(), from: dev.address, fromDevice: dev.cert.device, fromCert: dev.cert, type: env.type, body: env.body });
          }
          w.sent++;
          return { ids: [] };
        }
        case '/api/v1/inbox': return { envelopes: w.inbox.splice(0) };
        case '/api/v1/inbox/ack': return {};
      }
      throw new Error('not asked here: ' + u.pathname);
    },
  };
  const vault = { data: dev.data, save: async () => {} };
  w.e = new Engine(vault, net, { appVersion: '0.2.0', log: (line) => w.logged.push(line), clock: () => Date.now() });
  w.conv = (address) => w.e.snapshot().convs[address] || [];
  w.texts = (address) => w.conv(address).map((m) => `${m.dir}: ${m.text}`);
  return w;
}

// talk has Aylin and Kamran write to each other once, so each app has a
// session with the other, and both inboxes are read empty.
async function talk(s) {
  await s.A.e.syncContacts();
  await s.K.e.syncContacts();
  await s.A.e.sendText(kamran, 'Salam, Kamran.');
  await s.K.e.pollOnce();
  await s.K.e.sendText(aylin, 'Salam, Aylin.');
  await s.A.e.pollOnce();
  await s.K.e.pollOnce();
  assert.deepEqual(s.A.texts(kamran), ['out: Salam, Kamran.', 'in: Salam, Aylin.']);
  assert.deepEqual([s.A.inbox, s.K.inbox], [[], []]);
}

const REBUILT = /^Beta LLC set up its server again with a new key, confirmed by beta\.example and accepted by your organization\. Earlier messages stay here\.$/;

// C50: the app refused every certificate the new server made, as each
// device number came back with another key, so Kamran left Aylin's
// contacts and every message he sent was dropped.
test('a partner that set up its server again: its people are taken anew, and the conversation goes on', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  const ownPin = structuredClone(s.A.e.vault.data.pins[aylin]);
  // A colleague's conversation, which Beta's change leaves alone.
  s.A.e.vault.data.convs[nigar] = [{ id: 'N'.repeat(22), dir: 'in', kind: 'text', text: 'Salam.', at: Date.now(), received: Date.now() }];
  s.rebuild();
  await s.K.e.syncContacts();
  await s.A.e.syncContacts();
  // Listed again from the directory, not only kept as someone away.
  assert.deepEqual(s.A.e.snapshot().people.filter((p) => p.address === kamran).map((p) => Boolean(p.away)), [false]);
  assert.deepEqual(s.A.texts(kamran).slice(0, 2), ['out: Salam, Kamran.', 'in: Salam, Aylin.']);
  const notice = s.A.conv(kamran).at(-1);
  assert.equal(notice.dir, 'system');
  assert.match(notice.text, REBUILT);
  // Only Beta's: Aylin's own devices and her colleague's conversation stay
  // as they were.
  assert.deepEqual(s.A.texts(nigar), ['in: Salam.']);
  assert.deepEqual(s.A.e.vault.data.pins[kamran].devices, { 1: { identityKey: s.kamran.cert.identityKey, issued: 1001 } });
  assert.deepEqual(s.A.e.vault.data.pins[kamran].gone, {});
  assert.deepEqual(s.A.e.vault.data.pins[aylin], ownPin);

  // Both ways, with the new keys.
  const id = await s.A.e.sendText(kamran, 'Yeni serverə xoş gəldin.');
  assert.equal(s.A.conv(kamran).find((m) => m.id === id).status, 'sent');
  await s.K.e.pollOnce();
  assert.deepEqual(s.K.texts(aylin), ['in: Yeni serverə xoş gəldin.']);
  await s.K.e.sendText(aylin, 'Sağ ol.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(kamran).at(-1), 'in: Sağ ol.');
  assert.equal(s.A.conv(kamran).filter((m) => m.dir === 'system').length, 1, 'one notice, and nothing dropped');

  // A list read again changes nothing more.
  await s.A.e.syncContacts(true);
  assert.equal(s.A.conv(kamran).filter((m) => m.dir === 'system').length, 1);
});

test('a message from the new server that comes before the contacts are read again opens', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  s.rebuild();
  await s.K.e.syncContacts();
  await s.K.e.sendText(aylin, 'Mən yeni serverdəyəm.');
  await s.A.e.pollOnce();
  const conv = s.A.conv(kamran);
  assert.match(conv.at(-2).text, REBUILT);
  assert.equal(s.A.texts(kamran).at(-1), 'in: Mən yeni serverdəyəm.');
  assert.equal(conv.some((m) => /could not be opened/.test(m.text || '')), false);
});

test('what waited to go to a partner that set up its server again is not sent there', { timeout: 30000 }, async () => {
  // Read in the contacts: the message waits while Beta cannot take mail.
  let s = world();
  await talk(s);
  s.A.answer = () => { throw new HttpError(503, 'Beta LLC (beta.example) cannot be reached. Mohur will try again.'); };
  const waiting = await s.A.e.sendText(kamran, 'Written before.');
  assert.equal(s.A.conv(kamran).find((m) => m.id === waiting).status, 'waiting');
  s.rebuild();
  s.A.answer = () => {};
  const sent = s.A.sent;
  await s.A.e.syncContacts();
  let m = s.A.conv(kamran).find((x) => x.id === waiting);
  assert.deepEqual([m.status, m.reason], ['failed', 'Beta LLC set up its server again before this was sent. Send it again if you still want to.']);
  assert.deepEqual(s.A.e.vault.data.outbox, []);
  await s.A.e.flushOutbox();
  assert.equal(s.A.sent, sent);
  assert.deepEqual(s.K.inbox, []);

  // Found when the outbox is tried again: Alpha's server answers that
  // Kamran's devices changed, and the list read again shows why.
  s = world();
  await talk(s);
  s.A.answer = () => { throw new HttpError(503, 'Beta LLC (beta.example) cannot be reached. Mohur will try again.'); };
  const again = await s.A.e.sendText(kamran, 'Written before, tried after.');
  s.rebuild();
  s.A.answer = () => { throw new HttpError(409, 'That person\'s devices changed. Try again.'); };
  // Five seconds later, when it is tried again.
  const due = s.A.e.ticks() + 5000;
  s.A.e.ticks = () => due;
  await s.A.e.flushOutbox();
  m = s.A.conv(kamran).find((x) => x.id === again);
  assert.deepEqual([m.status, m.reason], ['failed', 'Beta LLC set up its server again before this was sent. Send it again if you still want to.']);
  assert.deepEqual(s.A.e.vault.data.outbox, []);
  assert.deepEqual(s.K.inbox, []);
});

test('a message whose person changed on the way is not tried again', { timeout: 30000 }, async () => {
  // Beta set up its server again: Alpha's server answers that Kamran's
  // devices changed, and the list read again shows why.
  let s = world();
  await talk(s);
  s.rebuild();
  let tries = 0;
  s.A.answer = () => {
    if (tries++ === 0) throw new HttpError(409, 'That person\'s devices changed. Try again.');
  };
  const id = await s.A.e.sendText(kamran, 'Just as it changed.');
  const m = s.A.conv(kamran).find((x) => x.id === id);
  assert.deepEqual([m.status, m.reason, tries], ['failed', 'Beta LLC set up its server again before this was sent. Send it again if you still want to.', 1]);
  assert.deepEqual(s.K.inbox, []);

  // Kamran left: the same.
  s = world();
  await talk(s);
  const at = Math.floor(Date.now() / 1000);
  tries = 0;
  s.A.answer = () => {
    if (tries++ === 0) {
      s.A.left = [{ address: kamran, name: 'Kamran Əliyev', left: at, sig: sign(s.beta.privateKey, ContextLeft, kamran, 'Kamran Əliyev', String(at)) }];
      throw new HttpError(409, 'That person\'s devices changed. Try again.');
    }
  };
  const gone = await s.A.e.sendText(kamran, 'As he left.');
  assert.deepEqual([s.A.conv(kamran).find((x) => x.id === gone).status, tries], ['failed', 1]);
  assert.deepEqual(s.K.inbox, []);
});

test('a new key from our server alone changes nothing, and the old key opens nothing after the change', { timeout: 30000 }, async () => {
  // Alpha's server gives Beta a new key its DNS record does not hold, or
  // its DNS gives no answer: Beta is blocked, and what was trusted stays.
  for (const dnsKey of ['old', null]) {
    const s = world();
    await talk(s);
    const before = structuredClone(s.A.e.vault.data);
    s.rebuild();
    s.A.dnsKey = dnsKey === 'old' ? s.old.beta.key : null;
    await s.A.e.syncContacts();
    const d = s.A.e.vault.data;
    assert.deepEqual([d.orgs['beta.example'].key, d.orgs['beta.example'].blocked], [s.old.beta.key, true]);
    assert.deepEqual([d.pins, d.signal.sessions, d.convs], [before.pins, before.signal.sessions, before.convs]);
    // Then the DNS record gives the new key too, read by the app started
    // again, which looks it up afresh.
    const again = app(s, s.aylin, () => s.beta, s.A.certs);
    await again.e.syncContacts();
    assert.match(again.conv(kamran).at(-1).text, REBUILT);
  }

  // The key Alpha's server lists again, read after read, is no change.
  const s = world();
  await talk(s);
  for (let i = 0; i < 3; i++) await s.A.e.syncContacts(true);
  assert.equal(s.A.conv(kamran).some((m) => m.dir === 'system'), false);

  // After the change, the old server's devices open nothing.
  s.rebuild();
  await s.K.e.syncContacts();
  await s.A.e.syncContacts();
  await s.old.K.e.sendText(aylin, 'From the old server.');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(kamran).includes('in: From the old server.'), false);
  assert.equal(s.A.e.vault.data.pins[kamran].devices[1].identityKey, s.kamran.cert.identityKey);
});

test('who left and who is blocked at a partner stay so after it set up its server again', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  // Leyla left Beta before; Aylin blocked Kamran.
  const at = Math.floor(Date.now() / 1000);
  const leylaOld = device(s.beta, leyla, 'Leyla Həsənova');
  s.A.e.vault.data.convs[leyla] = [{ id: 'L'.repeat(22), dir: 'in', kind: 'text', text: 'Sağ olun.', at: Date.now(), received: Date.now() }];
  s.A.e.vault.data.pins[leyla] = { name: 'Leyla Həsənova', devices: { 1: { identityKey: leylaOld.cert.identityKey, issued: 1001 } }, gone: {} };
  s.A.left = [{ address: leyla, name: 'Leyla Həsənova', left: at, sig: sign(s.beta.privateKey, ContextLeft, leyla, 'Leyla Həsənova', String(at)) }];
  await s.A.e.syncContacts();
  await s.A.e.block(kamran);
  // The new server knows nothing of her leaving, and lists her again.
  s.rebuild();
  const leylaNew = device(s.beta, leyla, 'Leyla Həsənova');
  s.A.left = [];
  s.A.certs = () => [s.aylin.cert, s.kamran.cert, leylaNew.cert];
  await s.A.e.syncContacts();
  const d = s.A.e.vault.data;
  assert.deepEqual(Object.keys(d.left), [leyla]);
  assert.ok(d.blocked[kamran]);
  assert.equal(Object.hasOwn(d.pins, leyla), false, 'her address stays closed here');
  assert.deepEqual(d.people.map((p) => p.address), [kamran]);
  await assert.rejects(s.A.e.sendText(kamran, 'x'), /You blocked this person/);
  await assert.rejects(s.A.e.sendText(leyla, 'x'), /left Beta LLC/);
});

test('a certificate that does not read as one is dropped once the contacts were read again', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  for (const fromCert of [null, 'x', {}, { ...s.kamran.cert, identityKey: 'AA' }, { ...s.kamran.cert, sig: 'AA' }]) {
    s.A.inbox.push({ id: crypto.randomUUID(), from: kamran, fromDevice: 1, fromCert, type: 2, body: 'AA' });
  }
  await s.A.e.pollOnce();
  assert.deepEqual(s.A.conv(kamran).filter((m) => /could not be opened/.test(m.text || '')).map((m) => m.text), ['5 messages could not be opened today and were dropped.']);
  assert.equal(s.A.conv(kamran).some((m) => REBUILT.test(m.text || '')), false);
  // Nothing was dropped from what the app trusts, and it goes on.
  await s.A.e.sendText(kamran, 'Still here.');
  await s.K.e.pollOnce();
  assert.equal(s.K.texts(aylin).at(-1), 'in: Still here.');
});

// row is how Aylin's app lists someone, or null.
const row = (s, address) => {
  const p = s.A.e.snapshot().people.find((x) => x.address === address);
  return p ? { name: p.name, org: p.org, away: p.away, awayOrg: p.awayOrg, unread: p.unread } : null;
};

// C56, C37: a partner disconnected, paused for a key change, or no longer
// letting Aylin write to it leaves its people out of her list; their
// conversations stay, to be read, with unread messages, and say why.
test('conversations with a partner no longer connected stay listed, say why, and come back as they were', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  await s.K.e.sendText(aylin, 'Did you see it?');
  await s.A.e.pollOnce();
  const before = s.A.texts(kamran);
  assert.deepEqual(row(s, kamran), { name: 'Kamran Əliyev', org: 'Beta LLC', away: false, awayOrg: false, unread: 2 });

  // Our server lists Beta no more, nor Kamran.
  s.A.off = true;
  s.A.certs = () => [s.aylin.cert];
  await s.A.e.syncContacts();
  assert.deepEqual(row(s, kamran), { name: 'Kamran Əliyev', org: 'Beta LLC', away: true, awayOrg: true, unread: 2 });
  assert.deepEqual(s.A.texts(kamran), before);
  assert.equal(s.A.e.vault.data.orgs['beta.example'].off, true);
  assert.deepEqual(s.A.e.vault.data.people, []);
  // Read here as anywhere.
  await s.A.e.markRead(kamran);
  assert.equal(row(s, kamran).unread, 0);

  // Connected again, but Kamran is not chosen for Aylin: only he is away.
  s.A.off = false;
  await s.A.e.syncContacts();
  assert.deepEqual(row(s, kamran), { name: 'Kamran Əliyev', org: 'Beta LLC', away: true, awayOrg: false, unread: 0 });
  assert.equal(Object.hasOwn(s.A.e.vault.data.orgs['beta.example'], 'off'), false);

  // Chosen again: listed, and written to.
  s.A.certs = () => [s.aylin.cert, s.kamran.cert];
  await s.A.e.syncContacts();
  assert.deepEqual(row(s, kamran), { name: 'Kamran Əliyev', org: 'Beta LLC', away: false, awayOrg: false, unread: 0 });
  await s.A.e.sendText(kamran, 'Back again.');
  await s.K.e.pollOnce();
  assert.equal(s.K.texts(aylin).at(-1), 'in: Back again.');
});

// A partner that set up its server again and does not list someone: what
// confirmed their name went with the old key, so the conversation stays
// under their address, until the new server lists them.
test('a conversation stays listed under the address when a partner set up its server again without the person', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  s.rebuild();
  s.A.certs = () => [s.aylin.cert];
  await s.A.e.syncContacts();
  assert.equal(Object.hasOwn(s.A.e.vault.data.pins, kamran), false);
  assert.deepEqual(row(s, kamran), { name: kamran, org: 'Beta LLC', away: true, awayOrg: false, unread: 1 });
  assert.deepEqual(s.A.texts(kamran).slice(0, 2), ['out: Salam, Kamran.', 'in: Salam, Aylin.']);
  assert.match(s.A.conv(kamran).at(-1).text, REBUILT);

  s.A.certs = () => [s.aylin.cert, s.kamran.cert];
  await s.A.e.syncContacts();
  assert.deepEqual(row(s, kamran), { name: 'Kamran Əliyev', org: 'Beta LLC', away: false, awayOrg: false, unread: 1 });
});

// S42: whoever answered Aylin's DNS, as on a café's Wi-Fi, could block Beta,
// and every message from Kamran then was dropped for good.
test('a spoofed DNS answer changes nothing for a partner whose key the app holds', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  const looked = s.A.looked;
  // Past the five minutes a key DNS gave is kept, too.
  const t0 = s.A.e.ticks();
  s.A.e.ticks = () => t0 + 6 * 60000;
  s.A.dnsKey = org('beta.example', 'Beta LLC').key;
  await s.A.e.syncContacts(true);
  await s.K.e.sendText(aylin, 'Still you?');
  await s.A.e.pollOnce();
  assert.equal(s.A.texts(kamran).at(-1), 'in: Still you?');
  assert.equal(s.A.looked, looked, 'a key held was looked up');
  assert.deepEqual(s.A.e.vault.data.orgs['beta.example'], { name: 'Beta LLC', key: s.beta.key, blocked: false });
});

// rowOf is what Aylin's app shows for someone in its list.
const rowOf = (s, address) => s.A.e.snapshot().people.find((x) => x.address === address);

// S42, S44: a partner with a new key that Aylin's computer cannot confirm
// is held with the old one, and what its people send waits in her app.
test('messages from a partner whose new key is not confirmed wait, in order, and open once it is', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  s.rebuild();
  s.A.dnsKey = null;
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.e.vault.data.orgs['beta.example'], { name: 'Beta LLC', key: s.old.beta.key, blocked: true, unconfirmed: 'down' });
  const r = rowOf(s, kamran);
  assert.deepEqual([r.name, r.away, r.unconfirmed, r.awayOrg], ['Kamran Əliyev', true, 'down', false]);
  await assert.rejects(s.A.e.sendText(kamran, 'Hello?'), /^Error: Beta LLC's key is not confirmed by its DNS record yet, so nothing can be sent there now\.$/);

  // Kamran's new app writes three times, read in batches of their own.
  await s.K.e.syncContacts();
  for (const text of ['Bir.', 'İki.']) {
    await s.K.e.sendText(aylin, text);
    await s.A.e.pollOnce();
  }
  // DNS answers now, but the third comes before the list is read again: it
  // waits behind the others, with nothing asked about it.
  await s.K.e.sendText(aylin, 'Üç.');
  s.A.dnsKey = undefined;
  const looked = s.A.looked;
  await s.A.e.pollOnce();
  assert.equal(s.A.looked, looked);
  assert.deepEqual(s.A.inbox, [], 'what waits was not acknowledged');
  assert.deepEqual(s.A.e.vault.data.waiting.map((w) => w.env.from), [kamran, kamran, kamran]);
  assert.equal(s.A.conv(kamran).some((m) => m.dir === 'system'), false);

  // The list read next confirms the key: each opens, in the order it came.
  await s.A.e.syncContacts();
  const texts = s.A.texts(kamran);
  assert.match(texts.at(-4), /^system: Beta LLC set up its server again/);
  assert.deepEqual(texts.slice(-3), ['in: Bir.', 'in: İki.', 'in: Üç.']);
  assert.equal(s.A.e.vault.data.waiting, undefined);
  assert.equal(rowOf(s, kamran).away, false);
  // Kamran's app hears that each arrived.
  await s.K.e.pollOnce();
  assert.deepEqual(s.K.conv(aylin).map((m) => m.status), ['delivered', 'delivered', 'delivered']);
});

test('messages from a partner never seen wait until its DNS gives its key', { timeout: 30000 }, async () => {
  for (const dnsKey of [null, 'own server\'s']) {
    const s = world();
    // Alpha's server lists Beta with a key of its own making, with DNS that
    // does not answer, or with DNS giving the real one.
    const fake = org('beta.example', 'Beta LLC');
    if (dnsKey) s.A.partnerKey = fake.key;
    else s.A.dnsKey = null;
    await s.A.e.syncContacts();
    assert.equal(Object.hasOwn(s.A.e.vault.data.orgs, 'beta.example'), false);
    assert.equal(rowOf(s, kamran), undefined);
    await s.K.e.syncContacts();
    await s.K.e.sendText(aylin, 'Salam, Aylin.');
    await s.A.e.pollOnce();
    assert.deepEqual([s.A.inbox, s.A.conv(kamran)], [[], []]);
    assert.equal(s.A.e.vault.data.waiting.length, 1);
    delete s.A.partnerKey;
    delete s.A.dnsKey;
    await s.A.e.syncContacts();
    assert.deepEqual(s.A.texts(kamran), ['in: Salam, Aylin.']);
    assert.equal(rowOf(s, kamran).away, false);
  }
});

test('a message waits while the list cannot be read, and opens at the next read', { timeout: 30000 }, async () => {
  const s = world();
  s.A.contactsDown = true;
  await s.K.e.syncContacts();
  await s.K.e.sendText(aylin, 'Salam.');
  await s.A.e.pollOnce();
  assert.deepEqual([s.A.inbox, s.A.e.vault.data.waiting.length], [[], 1]);
  s.A.contactsDown = false;
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.texts(kamran), ['in: Salam.']);
});

test('what waited and still does not check out is dropped once the list says so', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  s.rebuild();
  s.A.dnsKey = null;
  await s.A.e.syncContacts();
  for (const fromCert of [null, { ...s.kamran.cert, sig: 'AA' }, s.old.kamran.cert]) {
    s.A.inbox.push({ id: crypto.randomUUID(), from: kamran, fromDevice: 1, fromCert, type: 2, body: 'AA' });
  }
  await s.A.e.pollOnce();
  assert.equal(s.A.e.vault.data.waiting.length, 3);
  delete s.A.dnsKey;
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.conv(kamran).filter((m) => /could not be opened/.test(m.text || '')).map((m) => m.text), ['3 messages could not be opened today and were dropped.']);
  assert.equal(s.A.e.vault.data.waiting, undefined);
});

// F12: Kamran's admin pressed New device while a message to him waited. The
// app still held his old device, so the message went to it: no one could
// open it, and it showed as sent.
test('a message to someone between devices waits, says why, and goes to the new one once they are listed again', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  let now = 1000;
  s.A.e.ticks = () => now;
  const asked = [];
  s.A.answer = () => { throw new Unreachable('offline'); };
  const id = await s.A.e.sendText(kamran, 'The contract is ready.');
  s.A.answer = (body) => { asked.push(body.envelopes.map((e) => `${e.to}.${e.toDevice}`)); };

  s.A.certs = () => [s.aylin.cert];
  await s.A.e.syncContacts();
  const status = () => s.A.conv(kamran).filter((m) => m.dir === 'out').slice(1).map((m) => [m.status, m.reason]);
  const why = 'Kamran Əliyev is not on your list now. Your message waits until they are listed again.';
  for (let i = 0; i < 5; i++) {
    now += 60 * 60000;
    await s.A.e.flushOutbox();
    assert.deepEqual([status(), asked], [[['waiting', why]], []]);
  }
  // One written now waits as well, and a receipt still goes: it is for what
  // his old device sent.
  await s.A.e.sendText(kamran, 'Did you get it?');
  assert.deepEqual([status(), asked], [[['waiting', undefined], ['waiting', why]], []]);
  await s.A.e.markRead(kamran);
  assert.deepEqual(asked, [['kamran@beta.example.1']]);
  asked.length = 0;
  await s.A.e.flushOutbox();

  // He joined on a new computer: device 2, with keys of its own. What waited
  // goes at the next look, with no wait of up to ten minutes before it.
  const fresh = device(s.beta, kamran, 'Kamran Əliyev', 2);
  s.kamran = fresh;
  s.K = app(s, fresh, () => s.alpha, () => [fresh.cert, s.aylin.cert]);
  await s.K.e.syncContacts();
  s.A.certs = () => [s.aylin.cert, fresh.cert];
  await s.A.e.syncContacts();
  await s.A.e.flushOutbox();
  assert.deepEqual([status(), asked], [[['sent', undefined], ['sent', undefined]], [['kamran@beta.example.2'], ['kamran@beta.example.2']]]);
  assert.equal(s.A.conv(kamran).find((m) => m.id === id).status, 'sent');
  await s.K.e.pollOnce();
  assert.deepEqual(s.K.texts(aylin), ['in: The contract is ready.', 'in: Did you get it?']);
});

// F14: Beta came back with a key its DNS does not give, so a message there
// waited; then Alpha's admin removed Beta, and it went on waiting for a
// confirmation that nothing could bring.
test('what waits for a partner\'s new key is not sent once the partner is removed, and says so', { timeout: 30000 }, async () => {
  const s = world();
  await talk(s);
  let now = 1000;
  s.A.e.ticks = () => now;
  s.A.answer = () => { throw new Unreachable('offline'); };
  await s.A.e.sendText(kamran, 'Before the change.');
  s.A.answer = () => {};
  s.A.partnerKey = org('beta.example', 'Beta LLC').key;
  await s.A.e.syncContacts();
  const pass = async () => { now += 60 * 60000; await s.A.e.flushOutbox(); };
  await pass();
  const last = () => { const m = s.A.conv(kamran).findLast((x) => x.dir === 'out'); return [m.status, m.reason]; };
  assert.deepEqual(last(), ['waiting', 'Beta LLC\'s key is not confirmed yet. Your message waits until it is.']);
  assert.deepEqual([row(s, kamran).awayOrg, rowOf(s, kamran).unconfirmed], [false, 'record']);
  // A message from there that waits to be checked goes on waiting.
  s.A.e.vault.data.waiting = [{ env: { id: 'w', from: kamran, fromDevice: 1, fromCert: null, type: 2, body: 'AA' }, size: 10, arrived: Date.now(), received: Date.now() }];

  s.A.off = true;
  s.A.certs = () => [s.aylin.cert];
  const sent = s.A.sent;
  await s.A.e.syncContacts();
  await pass();
  assert.deepEqual([last(), s.A.sent - sent, s.A.e.vault.data.outbox], [['failed', 'Your organization is not connected with beta.example.'], 0, []]);
  assert.deepEqual([row(s, kamran).awayOrg, rowOf(s, kamran).unconfirmed], [true, '']);
  assert.equal(s.A.e.vault.data.waiting.length, 1);
  // One written now says the same.
  await assert.rejects(s.A.e.sendText(kamran, 'Hello?'), (e) => e instanceof NotSent && e.message === 'Your organization is not connected with beta.example.');
});
