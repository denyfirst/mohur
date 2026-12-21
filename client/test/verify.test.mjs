// The app's organization check, with DNS and HTTPS answers chosen by the test.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { b64, checkCert, checkDeparture, parseTXT, readTXT, sign, ContextDevice, ContextLeft, ContextOrg, TXTError } from '../src/core/proto.mjs';

function org(domain, server, name = 'Example LLC') {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const key = b64(publicKey.export({ format: 'der', type: 'spki' }).subarray(12));
  const doc = { v: 1, domain, name, server, key };
  doc.sig = sign(privateKey, ContextOrg, domain, name, server, key);
  return { doc, record: `v=mohur1 server=${server} key=${key}`, privateKey };
}

function engineWith(records, doc) {
  const net = { txt: async () => records, request: async () => doc };
  return new Engine({ data: null }, net);
}

test('an organization is trusted only when DNS, server and signature agree', async () => {
  const good = org('example.com', 'mohur.example.com');
  const ok = await engineWith([good.record], good.doc).verifyOrg('example.com');
  assert.equal(ok.key, good.doc.key);

  const other = org('example.com', 'mohur.example.com');
  const cases = {
    'no record': [[], good.doc],
    'record names another key': [[other.record], good.doc],
    'record names a server outside the domain': [[good.record.replace('mohur.example.com', 'mohur.evil.com')], good.doc],
    'document for another domain': [[good.record], { ...good.doc, domain: 'evil.com' }],
    'document with another server': [[good.record], { ...good.doc, server: 'other.example.com' }],
    'document name changed after signing': [[good.record], { ...good.doc, name: 'Someone Else' }],
    'two records': [[good.record, good.record], good.doc],
  };
  for (const [name, [records, doc]] of Object.entries(cases)) {
    await assert.rejects(engineWith(records, doc).verifyOrg('example.com'), Error, name);
  }
});

// C159: the app refused records the server reads as right, so the admin saw
// Verified and new people were told there was no valid record. These are
// the records internal/proto's TestParseTXTAsTheAppDoes reads, with K for
// the key: both must take and refuse the same.
const TAKEN = [
  'v=mohur1 server=mohur.example.com key=K',
  'v=mohur1 server=mohur.example.com key=K ',
  'v=mohur1 server=mohur.example.com key=K\t',
  'v=mohur1  server=mohur.example.com \u00a0 key=K\u0085',
  'v=mohur1 server=mohur.example.com key=K =x',
  'v=mohur1 constructor= server=mohur.example.com key=K',
  'v=mohur1 __proto__=x toString= server=mohur.example.com key=K',
  'v=mohur1 = server=mohur.example.com key=K',
  'v=mohur1 server=mohur.example.com key=K next=a=b',
];
const REFUSED = [
  'v=mohur1 =x =y server=mohur.example.com key=K',
  'v=mohur1 server=mohur.example.com key=K\ufeff',
  'v=mohur1 server=mohur.example.com key=K key=K',
  'v=mohur1 server=mohur.example.com server=mohur.example.com key=K',
  'v=mohur1 server=mohur.example.com key=K x',
  'v=mohur1 server=mohur.example.com',
  'v=mohur1 key=K',
  'v=mohur1 server=mohur.example.org key=K',
  'v=mohur1 server=mohur.example.com key=K=',
  'v=mohur1\tserver=mohur.example.com key=K',
  'v=mohur2 server=mohur.example.com key=K',
];

test('the app reads a DNS record as the server does (C159)', () => {
  const good = org('example.com', 'mohur.example.com');
  const k = good.doc.key;
  const withKey = (r) => r.replaceAll('K', k);
  for (const r of TAKEN) {
    assert.deepEqual(parseTXT([withKey(r)], 'example.com'), { server: 'mohur.example.com', key: k }, r);
    assert.deepEqual(readTXT(['google-site-verification=x', withKey(r)], 'example.com'), { server: 'mohur.example.com', key: k }, r);
  }
  for (const r of REFUSED) assert.throws(() => parseTXT([withKey(r)], 'example.com'), Error, r);
});

// C106: a computer not online yet was told its organization has no record.
test('a record that gives no key, or DNS that does not answer, says which (C106)', async () => {
  const good = org('example.com', 'mohur.example.com');
  const failing = (code) => { throw Object.assign(new Error('queryTxt ' + code), code ? { code } : {}); };
  const none = 'example.com has no Mohur DNS record. Ask your admin: they add it on their Domain page.';
  const down = 'DNS did not answer about example.com. Check that this computer is connected to the internet, and try again.';
  const many = 'example.com has more than one Mohur DNS record, so it cannot be trusted until your admin deletes all but one. Their Domain page says so.';
  const bad = 'example.com\'s Mohur DNS record cannot be read. Ask your admin to check it on their Domain page.';
  for (const [answer, said] of [
    [() => failing('ENOTFOUND'), none], [() => failing('ENODATA'), none], [() => [], none], [() => ['google-site-verification=x'], none],
    [() => failing('ETIMEOUT'), down], [() => failing('ECONNREFUSED'), down], [() => failing('ESERVFAIL'), down], [() => failing('EREFUSED'), down], [() => failing(), down],
    [() => [good.record, good.record], many], [() => [good.record, 'v=mohur1'], many],
    [() => ['"' + good.record + '"'], bad], [() => ['v=mohur1 nonsense'], bad], [() => [good.record + ' key=x'], bad], [() => 'v=mohur1', bad], [() => [7], bad],
  ]) {
    const net = { txt: async () => answer(), request: async () => good.doc };
    const e = new Engine({ data: { pending: {} }, save: async () => {} }, net);
    await assert.rejects(e.previewInvite('example.com/ABCD-EFGH-IJKL-MNOP'), (err) => err.message === said, String(answer));
    await assert.rejects(e.join('example.com/ABCD-EFGH-IJKL-MNOP'), (err) => err.message === said, String(answer));
  }
  for (const [records, why] of [[[], 'none'], [[good.record, good.record], 'many'], [['x v=mohur1'], 'bad'], [null, 'bad']]) {
    assert.throws(() => readTXT(records, 'example.com'), (err) => err instanceof TXTError && err.why === why);
  }
});

test('invites are read strictly', () => {
  assert.deepEqual(Engine.parseInvite(' Example.com/abcd-efgh-ijkl-mnop-qrst-uvwx '), { domain: 'example.com', code: 'ABCDEFGHIJKLMNOPQRSTUVWX' });
  for (const bad of ['', 'example.com', 'ABCD-EFGH', 'https://example.com/ABCD-EFGH-IJKL-MNOP', 'example.com/ABCD-1890-IJKL-MNOP', 'localhost/ABCDEFGHIJKLMNOPQRST']) {
    assert.throws(() => Engine.parseInvite(bad), Error, bad);
  }
});

test('a domain told with letters beyond ASCII is read as DNS has it, and nothing else is let in with it', () => {
  for (const [typed, domain] of [
    ['bücher.de/ABCD-EFGH-IJKL-MNOP', 'xn--bcher-kva.de'],
    [' BÜCHER.DE/abcd efgh ijkl mnop ', 'xn--bcher-kva.de'],
    ['xn--bcher-kva.de/ABCDEFGHIJKLMNOP', 'xn--bcher-kva.de'],
    ['пример.рф/ABCDEFGHIJKLMNOP', 'xn--e1afmkfd.xn--p1ai'],
  ]) {
    assert.deepEqual(Engine.parseInvite(typed), { domain, code: 'ABCDEFGHIJKLMNOP' }, typed);
    assert.deepEqual(Engine.parseLinkCode(typed), { domain, code: 'ABCDEFGHIJKLMNOP' }, typed);
  }
  // Characters that would read as another name, or as none, are refused.
  for (const bad of ['bü cher.de/ABCDEFGHIJKLMNOP', 'exa\u200bmple.com/ABCDEFGHIJKLMNOP', 'ex%61mple.com/ABCDEFGHIJKLMNOP',
    'example.com./ABCDEFGHIJKLMNOP', '-bad.de/ABCDEFGHIJKLMNOP', 'bücher/ABCDEFGHIJKLMNOP', 'a\u2024b.de/ABCDEFGHIJKLMNOP']) {
    assert.throws(() => Engine.parseInvite(bad), /does not look like a Mohur invite/, bad);
    assert.throws(() => Engine.parseLinkCode(bad), /does not look like a code from Mohur/, bad);
  }
});

test('a device certificate counts only for numbers the Signal library takes, 1 to 127', () => {
  const alpha = org('alpha.example', 'mohur.alpha.example');
  const ik = b64(Buffer.concat([Buffer.from([5]), crypto.randomBytes(32)]));
  const auth = b64(crypto.randomBytes(32));
  const cert = (device) => {
    const c = { address: 'aylin@alpha.example', name: 'Aylin', device, identityKey: ik, authKey: auth, issued: 1764720000 };
    c.sig = sign(alpha.privateKey, ContextDevice, c.address, c.name, String(device), ik, auth, String(c.issued));
    return c;
  };
  assert.equal(checkCert(cert(1), alpha.doc.key, 'alpha.example'), true);
  assert.equal(checkCert(cert(127), alpha.doc.key, 'alpha.example'), true);
  for (const device of [0, 128, 1 << 20, 1.5]) assert.equal(checkCert(cert(device), alpha.doc.key, 'alpha.example'), false, `device ${device}`);
});

test('a departure counts only as its own organization signed it', () => {
  const alpha = org('alpha.example', 'mohur.alpha.example');
  const other = org('alpha.example', 'mohur.alpha.example');
  const departure = (key = alpha.privateKey, d = {}, context = ContextLeft) => {
    const dep = { address: 'nigar@alpha.example', name: 'Nigar Quliyeva', left: 1764720000, ...d };
    dep.sig = sign(key, context, dep.address, dep.name, String(dep.left));
    return dep;
  };
  const good = departure();
  assert.equal(checkDeparture(good, alpha.doc.key, 'alpha.example'), true);
  const cases = {
    'signed by another key': [departure(other.privateKey), 'alpha.example'],
    'checked for another domain': [good, 'beta.example'],
    'for an address at another domain': [departure(alpha.privateKey, { address: 'nigar@beta.example' }), 'alpha.example'],
    'signed for another purpose': [departure(alpha.privateKey, {}, ContextDevice), 'alpha.example'],
    'address changed after signing': [{ ...good, address: 'murad@alpha.example' }, 'alpha.example'],
    'name changed after signing': [{ ...good, name: 'Someone Else' }, 'alpha.example'],
    'day changed after signing': [{ ...good, left: good.left + 1 }, 'alpha.example'],
    'no day': [departure(alpha.privateKey, { left: 0 }), 'alpha.example'],
    'a day before 1970': [departure(alpha.privateKey, { left: -5 }), 'alpha.example'],
    'a day that is not a whole number': [departure(alpha.privateKey, { left: 1.5 }), 'alpha.example'],
    'a day as text': [{ ...good, left: String(good.left) }, 'alpha.example'],
    'no name': [departure(alpha.privateKey, { name: '' }), 'alpha.example'],
    'a name too long': [departure(alpha.privateKey, { name: 'N'.repeat(201) }), 'alpha.example'],
    'a name that is not text': [{ ...good, name: ['Nigar Quliyeva'] }, 'alpha.example'],
    'a malformed address': [departure(alpha.privateKey, { address: 'nigar' }), 'alpha.example'],
    'no signature': [{ ...good, sig: undefined }, 'alpha.example'],
    'a signature that is not base64': [{ ...good, sig: '!!!' }, 'alpha.example'],
    'nothing': [null, 'alpha.example'],
    'not an object': ['nigar@alpha.example', 'alpha.example'],
  };
  for (const [name, [dep, domain]] of Object.entries(cases)) {
    assert.equal(checkDeparture(dep, alpha.doc.key, domain), false, name);
  }
});

test('an app deletes what its organization no longer keeps as it starts, even offline', async () => {
  const day = 24 * 60 * 60 * 1000;
  const hour = 60 * 60 * 1000;
  const now = Date.now();
  const data = {
    v: 1, retention: 30, orgs: {}, pins: {}, people: [], read: {}, notices: [],
    me: { address: 'aylin@alpha.example', name: 'Aylin', domain: 'alpha.example', server: 'mohur.alpha.example', orgName: 'Alpha LLC', device: 1 },
    convs: {
      'kamran@beta.example': [
        { id: 'a', dir: 'out', kind: 'text', text: 'written 31 days ago', at: now - 31 * day, status: 'delivered' },
        { id: 'b', dir: 'in', kind: 'text', text: 'dated long ago, arrived yesterday', at: now - 400 * day, received: now - day },
        { id: 'c', dir: 'system', kind: 'notice', text: 'a notice from 40 days ago', at: now - 40 * day },
        // The day itself is the line: an hour past it goes, an hour before stays.
        { id: 'f', dir: 'in', kind: 'text', text: 'arrived 30 days and an hour ago', at: now - day, received: now - 30 * day - hour },
        { id: 'g', dir: 'in', kind: 'text', text: 'arrived an hour short of 30 days ago', at: now - 40 * day, received: now - 30 * day + hour },
      ],
      'murad@alpha.example': [{ id: 'd', dir: 'in', kind: 'text', text: 'arrived 60 days ago', at: now - day, received: now - 60 * day }],
    },
    outbox: [{ to: 'kamran@beta.example', payload: { v: 1, kind: 'text', id: 'e', text: 'waiting 31 days', at: now - 31 * day } }],
  };
  let saved = 0;
  const offline = { request: async () => { throw new Error('offline'); }, txt: async () => { throw new Error('offline'); } };
  const app = new Engine({ data, save: async () => { saved++; } }, offline, { appVersion: '0.1.4' });
  await app.start();
  for (let i = 0; i < 50 && !saved; i++) await new Promise((r) => setTimeout(r, 20));
  await app.stop();
  assert.ok(saved > 0, 'nothing was saved');
  assert.deepEqual(Object.keys(data.convs), ['kamran@beta.example']);
  assert.deepEqual(data.convs['kamran@beta.example'].map((m) => m.id), ['b', 'g']);
  assert.deepEqual(data.outbox, []);
});

test('a removed app that keeps its conversations still deletes what its organization no longer keeps', async () => {
  const day = 24 * 60 * 60 * 1000;
  const now = Date.now();
  const data = {
    v: 1, retention: 7, orgs: {}, pins: {}, people: [], notices: [], outbox: [], time: { at: now - day, clock: now - day, gaps: [] },
    removed: { text: 'Alpha LLC removed you from Mohur on 1 December 2026. This app can no longer send or receive messages. Your conversations stay on this computer.', at: now - 2 * day },
    me: { address: 'aylin@alpha.example', name: 'Aylin', domain: 'alpha.example', server: 'mohur.alpha.example', orgName: 'Alpha LLC', device: 1 },
    convs: {
      'kamran@beta.example': [
        { id: 'a', dir: 'in', kind: 'text', text: 'arrived 8 days ago', at: now - 8 * day, received: now - 8 * day },
        { id: 'b', dir: 'out', kind: 'text', text: 'written 3 days ago', at: now - 3 * day, status: 'delivered' },
      ],
    },
  };
  let asked = 0;
  const net = { request: async () => { asked++; throw new Error('not asked'); }, txt: async () => { asked++; throw new Error('not asked'); } };
  const app = new Engine({ data, save: async () => {} }, net, { appVersion: '0.1.4' });
  await app.start();
  assert.equal(app.running, false, 'a removed app started');
  await assert.rejects(app.syncContacts(), /^Error: Alpha LLC removed you from Mohur/);
  await app.stop();
  assert.equal(asked, 0, 'a removed app asked its server');
  assert.deepEqual(data.convs['kamran@beta.example'].map((m) => m.id), ['b']);
  assert.equal(app.snapshot().retention, 7);
});

test('an odd retention in the vault deletes nothing', async () => {
  const day = 24 * 60 * 60 * 1000;
  const now = Date.now();
  for (const odd of [1, 3, -30, '30', 30.5, 1e9]) {
    const data = {
      v: 1, retention: odd, orgs: {}, pins: {}, people: [], read: {}, notices: [], outbox: [],
      me: { address: 'aylin@alpha.example', name: 'Aylin', domain: 'alpha.example', server: 'mohur.alpha.example', orgName: 'Alpha LLC', device: 1 },
      convs: { 'kamran@beta.example': [{ id: 'a', dir: 'in', kind: 'text', text: 'arrived 400 days ago', at: now - 400 * day, received: now - 400 * day }] },
    };
    const offline = { request: async () => { throw new Error('offline'); }, txt: async () => { throw new Error('offline'); } };
    const app = new Engine({ data, save: async () => {} }, offline, { appVersion: '0.1.4' });
    await app.start();
    await app.stop();
    assert.equal(data.convs['kamran@beta.example'].length, 1, String(odd));
    assert.equal(app.snapshot().retention, 0, String(odd));
  }
});
