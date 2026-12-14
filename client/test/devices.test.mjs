// A person's devices as the app keeps them: pins as a set, what the directory
// adds and drops, notices about added devices, and link codes. The server's
// answers are chosen by the test and signed by an organization key it holds.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { b64, sign, linkNumber, ContextDevice, ContextOrg } from '../src/core/proto.mjs';

function org(domain) {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  return { domain, key: b64(publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey };
}

const alpha = org('alpha.example');
const other = org('alpha.example');

// identityKey is the shape of a libsignal public key: 33 bytes, the first 5.
function identityKey() {
  const k = crypto.randomBytes(33);
  k[0] = 5;
  return b64(k);
}

function signed(o, c) {
  return { ...c, sig: sign(o.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
}

function cert(o, address, device, { name = 'Nigar Quliyeva', key = identityKey(), issued = 1000 + device } = {}) {
  return signed(o, { address, name, device, identityKey: key, authKey: b64(crypto.randomBytes(32)), issued });
}

const me = 'aylin@alpha.example';
const nigar = 'nigar@alpha.example';

// app is an engine signed in as Aylin's device 1, whose server answers the
// contacts and keys calls with what directory() and keys() give at the time.
function app(directory = () => [], keys = () => ({ bundles: [] })) {
  const auth = crypto.generateKeyPairSync('ed25519');
  const own = cert(alpha, me, 1, { name: 'Aylin' });
  const data = {
    v: 1, retention: 0, orgs: {}, people: [], read: {}, notices: [], outbox: [], convs: {},
    signal: { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 },
    pins: { [me]: { name: 'Aylin', devices: { 1: { identityKey: own.identityKey, issued: own.issued } }, gone: {} } },
    me: { address: me, name: 'Aylin', device: 1, domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: alpha.key, orgName: 'Alpha LLC',
      cert: own, auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })) },
  };
  const net = {
    txt: async () => { throw new Error('no DNS here'); },
    request: async (method, url) => {
      const path = new URL(url).pathname;
      if (path === '/api/v1/session/challenge') return { nonce: 'n' };
      if (path === '/api/v1/session') return { token: 't' };
      if (path === '/api/v1/keys') return keys();
      if (path === '/api/v1/contacts') {
        return { orgs: [{ domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key }], people: directory(), left: [], directory: 1, retention: 0 };
      }
      throw new Error('not asked here: ' + path);
    },
  };
  return new Engine({ data, save: async () => {} }, net, { appVersion: '0.1.6' });
}

const devicesOf = (e, address) => Object.keys(e.vault.data.pins[address].devices).map(Number);

test('pins from before several devices become a set', () => {
  const data = { read: {}, pins: { [nigar]: { device: 3, identityKey: 'k3', issued: 5, name: 'Nigar' }, 'x@y.example': { name: 'X', devices: { 2: { identityKey: 'k2', issued: 1 } }, gone: {} } } };
  new Engine({ data, save: async () => {} }, null);
  assert.deepEqual(data.pins[nigar], { name: 'Nigar', devices: { 3: { identityKey: 'k3', issued: 5 } }, gone: {} });
  assert.deepEqual(data.pins['x@y.example'], { name: 'X', devices: { 2: { identityKey: 'k2', issued: 1 } }, gone: {} });
});

test('a device number keeps its key, a person has at most five devices, and someone who left gains none', () => {
  const e = app();
  const first = cert(alpha, nigar, 1);
  assert.equal(e.acceptCert(first), 'new');
  assert.equal(e.acceptCert(first), 'same');
  assert.equal(e.acceptCert(cert(alpha, nigar, 1)), 'rejected', 'a known number with another key');
  assert.equal(e.acceptCert(cert(other, nigar, 2)), 'rejected', 'signed by another key');
  assert.equal(e.acceptCert({ ...cert(alpha, nigar, 2), name: 'Someone Else' }), 'rejected', 'changed after signing');
  for (const n of [2, 3, 4, 5]) assert.equal(e.acceptCert(cert(alpha, nigar, n)), 'added', 'device ' + n);
  assert.equal(e.acceptCert(cert(alpha, nigar, 6)), 'rejected', 'a sixth device');
  assert.deepEqual(devicesOf(e, nigar), [1, 2, 3, 4, 5]);
  assert.equal(e.acceptCert(first), 'same', 'a known device still checks out with five');

  e.vault.data.left = { [nigar]: { name: 'Nigar', at: Date.now() } };
  delete e.vault.data.pins[nigar].devices[5];
  assert.equal(e.acceptCert(cert(alpha, nigar, 7)), 'rejected', 'a device for someone who left');
  assert.equal(e.acceptCert(first), 'same', 'what someone who left sent before still opens');
});

test('a device the directory no longer lists gets nothing more, what it sent before still opens, and only the directory brings it back, with its old key', async () => {
  const one = cert(alpha, nigar, 1);
  const two = cert(alpha, nigar, 2);
  let listed = [one, two];
  const e = app(() => [{ address: nigar, name: 'Nigar Quliyeva', devices: listed }]);
  await e.syncContacts();
  assert.deepEqual(devicesOf(e, nigar), [1, 2]);
  assert.deepEqual(e.snapshot().people.map((p) => p.address), [nigar]);

  e.vault.data.signal.sessions[`${nigar}.2`] = 'kept';
  e.vault.data.signal.sessions[`${nigar}.1`] = 'kept';
  listed = [one];
  await e.syncContacts();
  assert.deepEqual(devicesOf(e, nigar), [1]);
  assert.deepEqual(e.vault.data.pins[nigar].gone, { 2: two.identityKey });
  assert.deepEqual(Object.keys(e.vault.data.signal.sessions).sort(), [`${nigar}.1`, `${nigar}.2`]);
  // Its certificate on a late message is taken for that message only.
  assert.equal(e.acceptCert(two), 'gone');
  assert.equal(e.acceptCert(cert(alpha, nigar, 2)), 'rejected');
  assert.deepEqual(devicesOf(e, nigar), [1]);
  const trusted = await e.identity.getIdentity({ name: () => nigar, deviceId: () => 2 });
  assert.equal(b64(trusted.serialize()), two.identityKey);
  assert.equal(await e.identity.getIdentity({ name: () => nigar, deviceId: () => 3 }), null);

  // The number again with another key is refused; with its own key it is
  // taken back, without telling of it again.
  e.vault.data.convs[nigar] = [{ id: 'a', dir: 'in', kind: 'text', text: 'hi', at: 1, received: 1 }];
  listed = [one, cert(alpha, nigar, 2)];
  await e.syncContacts();
  assert.deepEqual(devicesOf(e, nigar), [1]);
  listed = [one, two];
  await e.syncContacts();
  assert.deepEqual(devicesOf(e, nigar), [1, 2]);
  assert.deepEqual(e.vault.data.pins[nigar].gone, {});
  assert.equal(e.vault.data.convs[nigar].length, 1, 'a device that came back was told of again');

  // A list with a device of someone else, or none, changes nothing.
  for (const odd of [[one, cert(alpha, 'murad@alpha.example', 3)], [], 'one', [null]]) {
    listed = odd;
    await e.syncContacts();
    assert.deepEqual(devicesOf(e, nigar), [1, 2], JSON.stringify(odd));
  }

  // Only the latest hundred numbers are kept, and the sessions of the others go.
  const pin = e.vault.data.pins[nigar];
  for (let n = 10; n < 115; n++) {
    pin.gone[n] = 'k';
    e.vault.data.signal.sessions[`${nigar}.${n}`] = 'kept';
  }
  listed = [one, two];
  await e.syncContacts();
  assert.equal(Object.keys(pin.gone).length, 100);
  assert.equal(pin.gone[14], undefined);
  assert.equal(pin.gone[15], 'k');
  assert.equal(e.vault.data.signal.sessions[`${nigar}.14`], undefined);
  assert.equal(e.vault.data.signal.sessions[`${nigar}.15`], 'kept');
});

test('this computer is never dropped from its own set', async () => {
  const two = cert(alpha, me, 2, { name: 'Aylin' });
  const e = app(() => [{ address: me, name: 'Aylin', devices: [two] }]);
  await e.syncContacts();
  assert.deepEqual(devicesOf(e, me), [1, 2]);
  assert.deepEqual(e.snapshot().people, [], 'this person is listed as a contact');
});

test('a device added to one\'s own account is told of once this computer knows the account, and a partner\'s only where there is a conversation', async () => {
  const own = (n) => cert(alpha, me, n, { name: 'Aylin' });
  const [two, three] = [own(2), own(3)];
  let mine = [two];
  const nigarOne = cert(alpha, nigar, 1);
  const nigarTwo = cert(alpha, nigar, 2);
  let hers = [nigarOne];
  const e = app(() => [
    { address: me, name: 'Aylin', devices: [e.vault.data.me.cert, ...mine] },
    { address: nigar, name: 'Nigar Quliyeva', devices: hers },
  ]);
  // What the person had before this computer joined is not news.
  await e.syncContacts();
  assert.deepEqual(e.snapshot().added, []);
  assert.deepEqual(devicesOf(e, me), [1, 2]);

  mine = [two, three];
  hers = [nigarOne, nigarTwo];
  await e.syncContacts();
  const added = e.snapshot().added;
  assert.equal(added.length, 1);
  assert.equal(added[0].device, 3);
  assert.equal(e.vault.data.convs[nigar], undefined, 'a conversation was made for a notice');

  // Removed again, the notice goes with it.
  mine = [two];
  await e.syncContacts();
  assert.deepEqual(e.snapshot().added, []);

  // A device added where there is a conversation is told of there.
  e.vault.data.convs[nigar] = [{ id: 'a', dir: 'in', kind: 'text', text: 'hi', at: 1, received: 1 }];
  hers = [nigarOne, nigarTwo, cert(alpha, nigar, 3)];
  mine = [two, own(4)];
  await e.syncContacts();
  const conv = e.vault.data.convs[nigar];
  assert.equal(conv.length, 2);
  assert.equal(conv[1].text, 'Nigar Quliyeva added a device. It was confirmed by alpha.example.');
  const [notice] = e.snapshot().added;
  assert.equal(notice.device, 4);
  await e.dismissNotice('not one');
  assert.equal(e.snapshot().added.length, 1);
  await e.dismissNotice(notice.id);
  assert.deepEqual(e.snapshot().added, []);
});

test('link codes are read like invites, and the number both screens show depends on the code and both keys', () => {
  const typed = Engine.parseLinkCode('  ALPHA.example/abcd-efgh ijkl-mnop  ');
  assert.deepEqual(typed, { domain: 'alpha.example', code: 'ABCDEFGHIJKLMNOP' });
  for (const bad of ['', 'alpha.example', 'ABCD-EFGH-IJKL-MNOP', 'alpha/ABCD-EFGH-IJKL-MNOP', 'alpha.example/ABCD-EFGH', 'alpha.example/ABCD-EFGH-IJKL-MNO1', null]) {
    assert.throws(() => Engine.parseLinkCode(bad), /does not look like a code from Mohur/, String(bad));
  }
  const code = `${typed.domain}/${typed.code}`;
  const [ik, ak] = [identityKey(), b64(crypto.randomBytes(32))];
  const n = linkNumber(code, ik, ak);
  assert.match(n, /^\d{6}$/);
  assert.equal(linkNumber(code, ik, ak), n);
  const shown = Engine.parseLinkCode('alpha.example/ABCD-EFGH-IJKL-MNOP');
  assert.equal(linkNumber(`${shown.domain}/${shown.code}`, ik, ak), n, 'the code as shown and as typed');
  assert.notEqual(linkNumber('alpha.example/ABCDEFGHIJKLMNOQ', ik, ak), n);
  assert.notEqual(linkNumber(code, identityKey(), ak), n);
  assert.notEqual(linkNumber(code, ik, b64(crypto.randomBytes(32))), n);
});

test('a code is made, answered and approved only through this person\'s server, and the device list is read with care', async () => {
  const e = app();
  const asked = [];
  let answer = {};
  const inner = e.net.request;
  e.net.request = async (method, url, opts = {}) => {
    const path = new URL(url).pathname;
    if (path.startsWith('/api/v1/devices')) {
      asked.push([method, path, opts.body]);
      const a = answer[method + ' ' + path];
      if (a instanceof Error) throw a;
      return a;
    }
    return inner(method, url, opts);
  };
  await assert.rejects(e.approveCode(), /No computer has answered/);
  assert.deepEqual(await e.codeAnswered(), { state: 'over' });
  for (const odd of [{ code: 'beta.example/ABCD-EFGH-IJKL-MNOP', link: 'l', expires: 9 }, { code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', expires: 9 },
    { code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', link: 'l' }, { code: 'nonsense', link: 'l', expires: 9 }, null]) {
    answer = { 'POST /api/v1/devices/link': odd };
    await assert.rejects(e.showCode(), Error, JSON.stringify(odd));
  }
  answer = { 'POST /api/v1/devices/link': { code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', link: 'l1', expires: 9 } };
  assert.deepEqual(await e.showCode(), { code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', expires: 9000 });
  answer = { 'GET /api/v1/devices/link': { link: 'l1', expires: 9 } };
  assert.equal((await e.codeAnswered()).state, 'waiting');
  // Keys of the wrong shape end the code; nothing can be approved with it.
  answer = { 'GET /api/v1/devices/link': { link: 'l1', expires: 9, asked: { label: 'PC', identityKey: b64(Buffer.alloc(33, 6)), authKey: b64(crypto.randomBytes(32)) } } };
  assert.equal((await e.codeAnswered()).state, 'over');
  await assert.rejects(e.approveCode(), /No computer has answered/);

  answer = { 'POST /api/v1/devices/link': { code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', link: 'l2', expires: 9 } };
  await e.showCode();
  // Another link than the one shown here is not this code.
  answer = { 'GET /api/v1/devices/link': { link: 'l1', expires: 9 } };
  assert.equal((await e.codeAnswered()).state, 'over');
  answer = { 'POST /api/v1/devices/link': { code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', link: 'l3', expires: 9 } };
  await e.showCode();
  const ik = identityKey();
  const ak = b64(crypto.randomBytes(32));
  answer = { 'GET /api/v1/devices/link': { link: 'l3', expires: 9, asked: { label: 'DESKTOP‮-7Q2', identityKey: ik, authKey: ak } } };
  const got = await e.codeAnswered();
  assert.deepEqual(got, { state: 'asked', code: 'alpha.example/ABCD-EFGH-IJKL-MNOP', expires: 9000, label: 'DESKTOP-7Q2',
    number: linkNumber('alpha.example/ABCDEFGHIJKLMNOP', ik, ak) });
  answer = { 'POST /api/v1/devices/link/approve': { device: 2 } };
  // The contacts the approval reads again are the test's: none.
  assert.deepEqual(await e.approveCode(), { device: 2 });
  const [, , body] = asked.at(-1);
  assert.equal(body.link, 'l3');
  assert.equal(Object.keys(body).sort().join(), 'link,sig');
  assert.deepEqual(await e.codeAnswered(), { state: 'over' }, 'an approved code is over');

  answer = { 'GET /api/v1/devices': { devices: [
    { id: 1, label: 'LAPTOP', joined: 5, app: '0.1.6' },
    { id: 2, label: 'DESKTOP​', joined: 'soon', addedBy: 1, app: '<b>' },
    { id: 0, label: 'none' }, { id: 'x' }, null,
  ], most: 9 } };
  assert.deepEqual(await e.ownDevices(), { most: 5, devices: [
    { id: 1, label: 'LAPTOP', joined: 5000, addedBy: 0, app: '0.1.6', this: true },
    { id: 2, label: 'DESKTOP', joined: 0, addedBy: 1, app: '', this: false },
  ] });
  await assert.rejects(e.removeDevice(0), /Choose a device/);
  await assert.rejects(e.removeDevice('2'), /Choose a device/);
});

test('keys handed out for someone else, or that do not check out, start no session, and the message waits', async () => {
  const murad = cert(alpha, 'murad@alpha.example', 1);
  const bad = { pub: 'AA', sig: 'AA', id: 1 };
  const e = app(() => [], () => ({ bundles: [
    { cert: murad, registrationId: 1, signedPreKey: bad, kyberPreKey: bad },
    { cert: cert(alpha, nigar, 1), registrationId: 1, signedPreKey: bad, kyberPreKey: bad },
  ] }));
  const logged = [];
  e.log = (m) => logged.push(m);
  await e.sendText(nigar, 'hello');
  assert.equal(e.vault.data.pins['murad@alpha.example'], undefined, 'pinned from keys for another address');
  assert.deepEqual(Object.keys(e.vault.data.signal.sessions), []);
  assert.equal(e.vault.data.convs[nigar][0].status, 'waiting');
  assert.deepEqual(e.vault.data.outbox.map((i) => i.to), [nigar]);
  assert.equal(logged.length, 1);
  assert.match(logged[0], /^a device of nigar@alpha.example has keys that do not check out/);
  await assert.rejects(e.sendText(me, 'to myself'), /That is you/);
});

test('a new computer takes only a certificate for its own keys, from its own organization', async () => {
  const doc = { v: 1, domain: 'alpha.example', name: 'Alpha LLC', server: 'mohur.alpha.example', key: alpha.key };
  doc.sig = sign(alpha.privateKey, ContextOrg, doc.domain, doc.name, doc.server, doc.key);
  let result = () => ({ state: 'waiting' });
  const net = {
    txt: async () => [`v=mohur1 server=${doc.server} key=${doc.key}`],
    request: async (method, url) => {
      const path = new URL(url).pathname;
      if (path === '/.well-known/mohur') return doc;
      if (path === '/api/v1/devices/link/ask') return { expires: 9 };
      if (path === '/api/v1/devices/link/result') return result();
      throw new Error('not asked here: ' + path);
    },
  };
  const e = new Engine({ data: null, save: async () => {} }, net, { label: 'DESKTOP', appVersion: '0.1.6' });
  const asked = await e.askToAdd('alpha.example/abcd-efgh-ijkl-mnop');
  const p = e.vault.data.pending;
  assert.deepEqual(asked, { org: 'Alpha LLC', domain: 'alpha.example', number: linkNumber('alpha.example/ABCDEFGHIJKLMNOP', p.identityKey, p.authKey) });
  assert.deepEqual(await e.addedYet(), { state: 'waiting' });
  // A restart shows the same number while it waits; starting again forgets
  // the code.
  assert.deepEqual(e.snapshot(), { joined: false, linking: { org: 'Alpha LLC', domain: 'alpha.example', number: asked.number } });
  await e.forgetLink();
  assert.deepEqual(e.snapshot(), { joined: false });
  await assert.rejects(e.addedYet(), /Enter a code first/);
  await e.forgetLink();
  const again = await e.askToAdd('alpha.example/ABCD-EFGH-IJKL-MNOP');
  assert.notEqual(e.vault.data.pending.identityKey, p.identityKey, 'the keys sent with the first code are used again');
  Object.assign(p, e.vault.data.pending);
  assert.equal(again.number, linkNumber('alpha.example/ABCDEFGHIJKLMNOP', p.identityKey, p.authKey));
  const mine = (o, fields = {}) => signed(o, { address: me, name: 'Aylin', device: 2, identityKey: p.identityKey, authKey: p.authKey, issued: 7, ...fields });
  for (const [name, c] of Object.entries({
    'another identity key': mine(alpha, { identityKey: identityKey() }),
    'another sign-in key': mine(alpha, { authKey: b64(crypto.randomBytes(32)) }),
    'signed by another key': mine(other),
    'an address elsewhere': mine(alpha, { address: 'aylin@beta.example' }),
    'none': undefined,
  })) {
    result = () => ({ state: 'added', cert: c });
    await assert.rejects(e.addedYet(), /does not match this device/, name);
    assert.equal(e.joined, false, name);
  }
  result = () => ({ state: 'gone' });
  await assert.rejects(e.addedYet(), /does not know/);
  result = () => ({ state: 'added', cert: mine(alpha) });
  assert.deepEqual(await e.addedYet(), { state: 'added', address: me, name: 'Aylin', org: 'Alpha LLC' });
  assert.equal(e.me.device, 2);
  assert.deepEqual(Object.keys(e.vault.data.pins[me].devices), ['2']);
  await assert.rejects(e.addedYet(), /already joined/);
  await assert.rejects(e.askToAdd('alpha.example/ABCD-EFGH-IJKL-MNOP'), /already joined/);
  await assert.rejects(e.forgetLink(), /already joined/);
});

test('a computer joining again with a code says what that does to what it set aside, while it waits too, and takes it back', async () => {
  const doc = { v: 1, domain: 'alpha.example', name: 'Alpha LLC', server: 'mohur.alpha.example', key: alpha.key };
  doc.sig = sign(alpha.privateKey, ContextOrg, doc.domain, doc.name, doc.server, doc.key);
  let result = () => ({ state: 'waiting' });
  const net = {
    txt: async () => [`v=mohur1 server=${doc.server} key=${doc.key}`],
    request: async (method, url) => {
      const path = new URL(url).pathname;
      if (path === '/.well-known/mohur') return doc;
      if (path === '/api/v1/devices/link/ask') return { expires: 9 };
      if (path === '/api/v1/devices/link/result') return result();
      throw new Error('not asked here: ' + path);
    },
  };
  const kept = { v: 1, me: { address: me, name: 'Aylin', device: 1, domain: 'alpha.example', orgKey: alpha.key, orgName: 'Alpha LLC' },
    convs: { [nigar]: [{ id: 'm1', dir: 'in', kind: 'text', text: 'Hello, Aylin.', at: 1 }] }, read: { [nigar]: 1 }, pins: {}, orgs: {} };
  const e = new Engine({ data: { v: 1, me: null, kept }, save: async () => {} }, net, { label: 'DESKTOP', appVersion: '0.1.6' });
  const asked = await e.askToAdd('alpha.example/abcd-efgh-ijkl-mnop');
  const set = { org: 'Alpha LLC', domain: 'alpha.example' };
  assert.deepEqual([asked.kept, asked.keptFate], [set, 'same']);
  assert.deepEqual(e.snapshot(), { joined: false, kept: set, linking: { org: 'Alpha LLC', domain: 'alpha.example', number: asked.number, keptFate: 'same' } });
  kept.me.orgKey = other.key;
  assert.equal(e.snapshot().linking.keptFate, 'new-key');
  kept.me.domain = 'beta.example';
  assert.equal(e.snapshot().linking.keptFate, 'other');
  Object.assign(kept.me, { domain: 'alpha.example', orgKey: alpha.key });
  await e.forgetLink();
  assert.deepEqual(e.snapshot(), { joined: false, kept: set });
  const again = await e.askToAdd('alpha.example/ABCD-EFGH-IJKL-MNOP');
  const p = e.vault.data.pending;
  result = () => ({ state: 'added', cert: signed(alpha, { address: me, name: 'Aylin', device: 2, identityKey: p.identityKey, authKey: p.authKey, issued: 7 }) });
  assert.equal(again.keptFate, 'same');
  await e.addedYet();
  assert.equal(e.vault.data.kept, undefined);
  assert.deepEqual(e.vault.data.convs[nigar].map((m) => m.text), ['Hello, Aylin.']);
  assert.deepEqual(e.vault.data.read, { [nigar]: 1 });
});
