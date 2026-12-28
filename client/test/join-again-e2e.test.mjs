// Joining again, end to end: two real Mohur servers (mohur-lab), real DNS
// answers and TLS, and engines with libsignal. An app its server does not
// know, or removed, sets its conversations aside and joins with a new invite.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import https from 'node:https';
import os from 'node:os';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { Engine } from '../src/core/engine.mjs';
import { Net, Unreachable } from '../src/core/net.mjs';
import { b64 } from '../src/core/proto.mjs';
import { Vault } from '../src/core/vault.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-again-'));
let lab;
let labProc;

before(async () => {
  const exe = path.join(tmp, process.platform === 'win32' ? 'mohur-lab.exe' : 'mohur-lab');
  execFileSync('go', ['build', '-o', exe, './cmd/mohur-lab'], { cwd: root, stdio: 'inherit', env: { ...process.env, GOTOOLCHAIN: process.env.GOTOOLCHAIN || 'go1.27.5' } });
  labProc = spawn(exe, ['-dir', path.join(tmp, 'lab'), '-orgs', 'alpha.again.test,beta.again.test', '-invite', 'beta.again.test:kamran:Kamran Əliyev'], { stdio: ['pipe', 'pipe', 'pipe'] });
  labProc.stderr.on('data', (c) => process.stderr.write(c));
  await new Promise((resolve, reject) => {
    let out = '';
    labProc.stdout.on('data', (c) => { out += c; if (out.includes('READY')) resolve(); });
    labProc.on('exit', (code) => reject(new Error('lab exited ' + code)));
  });
  lab = JSON.parse(fs.readFileSync(path.join(tmp, 'lab', 'lab.json'), 'utf8'));
});

after(() => {
  if (labProc) labProc.stdin.end();
});

const appVersion = JSON.parse(fs.readFileSync(path.join(root, 'client', 'package.json'), 'utf8')).version;

async function engine(name) {
  const key = crypto.randomBytes(32);
  const vault = await Vault.open(path.join(tmp, name, 'vault.bin'), async () => key);
  const net = new Net({ resolver: lab.resolver, extraCA: fs.readFileSync(lab.ca, 'utf8') });
  return new Engine(vault, net, { label: name, appVersion });
}

// adminCall signs in to an organization's admin pages, as an admin does in a
// browser, once per organization, and makes a call there.
const adminCookies = {};
async function adminCall(domain, apiPath, body) {
  const o = lab.orgs[domain];
  const [host, port] = o.server.split(':');
  const [ip] = o.listen.split(':');
  const ca = fs.readFileSync(lab.ca, 'utf8');
  const call = (p, data, cookie) => new Promise((resolve, reject) => {
    const payload = data === undefined ? null : Buffer.from(JSON.stringify(data));
    const req = https.request({ host: ip, port: Number(port), servername: host, ca, method: payload ? 'POST' : 'GET', path: '/admin/api/' + p,
      headers: { Host: o.server, Origin: 'https://' + o.server, 'X-Mohur': '1', ...(payload ? { 'Content-Type': 'application/json' } : {}), ...(cookie ? { Cookie: cookie } : {}) } }, (res) => {
      let text = '';
      res.on('data', (c) => { text += c; });
      res.on('end', () => resolve({ status: res.statusCode, body: text ? JSON.parse(text) : null, cookie: (res.headers['set-cookie'] || []).map((c) => c.split(';')[0]).join('; ') }));
    });
    req.on('error', reject);
    req.end(payload);
  });
  if (!adminCookies[domain]) {
    // The next step's code: the lab's setup already spent the current one.
    const signin = await call('signin', { username: o.admin, password: o.password, code: totp(o.seed, Math.floor(Date.now() / 30000) + 1) });
    assert.equal(signin.status, 200, JSON.stringify(signin.body));
    adminCookies[domain] = signin.cookie;
  }
  const res = await call(apiPath, body, adminCookies[domain]);
  assert.equal(res.status, 200, JSON.stringify(res.body));
  return res.body;
}

// totp is RFC 6238 as authenticator apps compute it, for the lab admin.
function totp(seed, step) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  const bits = [...seed].map((c) => alphabet.indexOf(c).toString(2).padStart(5, '0')).join('');
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(step));
  const h = crypto.createHmac('sha1', key).update(msg).digest();
  return String((h.readUInt32BE(h[h.length - 1] & 15) & 0x7fffffff) % 1000000).padStart(6, '0');
}

async function joinAs(app, domain, username, name, partners) {
  await app.join((await adminCall(domain, 'people/invite', { username, name, partners })).invite);
  await app.syncContacts();
}

const texts = (app, from) => (app.snapshot().convs[from] || []).filter((m) => m.dir === 'in').map((m) => m.text);

// holdSignIn starts a sign-in and holds the server's answer until released,
// as a slow network does, so the app can change meanwhile.
async function holdSignIn(app) {
  const request = app.net.request;
  let release;
  let reached;
  const held = new Promise((resolve) => { release = resolve; });
  const asked = new Promise((resolve) => { reached = resolve; });
  app.net.request = async (...args) => {
    if (!String(args[1]).endsWith('/api/v1/session')) return request.apply(app.net, args);
    reached();
    const answer = request.apply(app.net, args);
    answer.catch(() => {});
    await held;
    return answer;
  };
  app.token = null;
  const late = app.signIn();
  late.catch(() => {});
  await asked;
  return { late, release: () => { app.net.request = request; release(); } };
}

let kamran;

test('an app its server does not know says so, sets its conversations aside to join again, and gets them back with the same organization', async () => {
  const ZAUR = 'zaur@alpha.again.test';
  const KAMRAN = 'kamran@beta.again.test';
  kamran = await engine('kamran');
  await kamran.join(lab.invites[KAMRAN]);
  const zaur = await engine('zaur');
  await joinAs(zaur, 'alpha.again.test', 'zaur', 'Zaur Həsənli', ['beta.again.test']);
  await kamran.syncContacts(true);
  await zaur.sendText(KAMRAN, 'Hello from Zaur.');
  await kamran.sendText(ZAUR, 'Hello, Zaur.');
  while (await zaur.pollOnce() > 0) { /* drain */ }
  assert.deepEqual(texts(zaur, KAMRAN), ['Hello, Zaur.']);
  assert.equal(await zaur.markRead(KAMRAN), true);
  const data = crypto.randomBytes(40000);
  await zaur.sendFile(KAMRAN, { name: 'plan.pdf', type: 'application/pdf', data });
  const fileId = zaur.snapshot().convs[KAMRAN].at(-1).id;
  const kamranPin = JSON.stringify(zaur.vault.data.pins[KAMRAN]);
  const betaOrg = JSON.stringify(zaur.vault.data.orgs['beta.again.test']);
  const first = zaur.me.device;
  // An app still part of its organization does not join again.
  await assert.rejects(zaur.joinAgain(), /still part of its organization/);

  // A key the server does not take proves nothing, so it hears what a
  // computer the server does not know hears: nobody learns who has Mohur.
  // The right key signs in again and ends that.
  const auth = zaur.vault.data.me.auth;
  zaur.vault.data.me.auth = b64(crypto.generateKeyPairSync('ed25519').privateKey.export({ format: 'der', type: 'pkcs8' }));
  zaur.token = null;
  await assert.rejects(zaur.syncContacts(), /Your server does not know this computer.*Join again\.$/);
  assert.match(zaur.snapshot().unknown, /does not know this computer/);
  zaur.vault.data.me.auth = auth;
  zaur.token = null;
  await zaur.syncContacts();
  assert.equal(zaur.snapshot().unknown, '');

  // A number its server never gave, as after a copy from before it joined.
  const forget = () => { zaur.vault.data.me.device = 90; zaur.token = null; };
  forget();
  await assert.rejects(zaur.syncContacts(), /Your server does not know this computer.*Join again\.$/);
  assert.match(zaur.snapshot().unknown, /does not know this computer/);
  assert.equal(zaur.snapshot().removed, '');
  // A server that knows it again ends that.
  zaur.vault.data.me.device = first;
  zaur.token = null;
  await zaur.syncContacts();
  assert.equal(zaur.snapshot().unknown, '');
  forget();
  await assert.rejects(zaur.syncContacts(), /does not know this computer/);
  // A message that never went out, and a person this app trusted here.
  zaur.vault.data.convs[KAMRAN].push({ id: 'waiting-1', dir: 'out', kind: 'text', text: 'Still waiting', at: Date.now(), status: 'waiting' });
  const ghost = { name: 'Someone', devices: { 3: { identityKey: 'k', issued: 1 } }, gone: {} };
  zaur.vault.data.pins['ghost@alpha.again.test'] = ghost;

  // A sign-in still under way when the app sets everything aside: the
  // answer was for the computer set aside, and is not kept.
  zaur.vault.data.me.device = first;
  const slow = await holdSignIn(zaur);
  await zaur.joinAgain();
  slow.release();
  await assert.rejects(slow.late, /^Error: This app is joining again\.$/);
  assert.equal(zaur.token, null);
  await zaur.backToKept();
  forget();

  // Joining again sets everything aside; the person can go back to it.
  await zaur.joinAgain();
  assert.deepEqual(zaur.snapshot(), { joined: false, kept: { org: 'Alpha LLC', domain: 'alpha.again.test' } });
  await assert.rejects(zaur.joinAgain(), /joining already/);
  await zaur.backToKept();
  assert.equal(zaur.joined, true);
  assert.match(zaur.snapshot().unknown, /does not know this computer/);
  assert.deepEqual(texts(zaur, KAMRAN), ['Hello, Zaur.']);
  await assert.rejects(zaur.backToKept(), /nothing to go back to/);
  const read = JSON.stringify(zaur.vault.data.read);
  await zaur.joinAgain();
  // Starting asks nothing yet, and keeps the copies of files it sent.
  try {
    await zaur.start();
    assert.equal(zaur.running, false);
  } finally {
    await zaur.stop();
  }
  assert.equal(fs.readdirSync(path.join(tmp, 'zaur', 'sent')).includes(fileId), true);

  // The new invite: the same organization brings the conversations back;
  // another deletes them; a different key for it is said plainly.
  const reset = await adminCall('alpha.again.test', 'people/reset', { username: 'zaur' });
  const same = await zaur.previewInvite(reset.invite);
  assert.deepEqual([same.name, same.keptFate, same.kept], ['Alpha LLC', 'same', { org: 'Alpha LLC', domain: 'alpha.again.test' }]);
  const elsewhere = await adminCall('beta.again.test', 'people/invite', { username: 'orxan', name: 'Orxan Əliyev', partners: [] });
  assert.equal((await zaur.previewInvite(elsewhere.invite)).keptFate, 'other');
  const verify = zaur.verifyOrg;
  zaur.verifyOrg = async (domain) => ({ ...(await verify.call(zaur, domain)), key: b64(crypto.randomBytes(32)) });
  try {
    assert.equal((await zaur.previewInvite(reset.invite)).keptFate, 'new-key');
  } finally {
    zaur.verifyOrg = verify;
  }

  await zaur.join(reset.invite);
  const d = zaur.vault.data;
  assert.ok(zaur.me.device > first, 'a new number');
  assert.equal(d.kept, undefined);
  assert.equal(zaur.snapshot().unknown, '');
  assert.deepEqual(texts(zaur, KAMRAN), ['Hello, Zaur.']);
  assert.equal(d.convs[KAMRAN].find((m) => m.id === 'waiting-1').status, 'failed');
  assert.equal(JSON.stringify(d.pins[KAMRAN]), kamranPin, 'the partner is trusted as before');
  assert.deepEqual(d.pins['ghost@alpha.again.test'], ghost);
  assert.deepEqual(Object.keys(d.pins[ZAUR].devices).map(Number), [zaur.me.device]);
  assert.deepEqual(d.signal.sessions, {});
  assert.equal(JSON.stringify(d.orgs['beta.again.test']), betaOrg);
  assert.equal(JSON.stringify(d.read), read);
  assert.ok((await zaur.openFile(KAMRAN, fileId)).data.equals(data), 'a file it sent opens again');

  // The new computer writes, and is written to.
  await zaur.syncContacts(true);
  await kamran.syncContacts(true);
  await zaur.sendText(KAMRAN, 'Back again.');
  while (await kamran.pollOnce() > 0) { /* drain */ }
  assert.equal(texts(kamran, ZAUR).at(-1), 'Back again.');
  await kamran.sendText(ZAUR, 'Welcome back.');
  while (await zaur.pollOnce() > 0) { /* drain */ }
  assert.equal(texts(zaur, KAMRAN).at(-1), 'Welcome back.');

  // Under a new user name, the old one is someone else: this app does not
  // trust it as itself any more. The people it trusted there stay.
  zaur.vault.data.pins['ghost@alpha.again.test'] = ghost;
  forget();
  await assert.rejects(zaur.syncContacts(), /does not know this computer/);
  await zaur.joinAgain();
  await zaur.join((await adminCall('alpha.again.test', 'people/invite', { username: 'zaurh', name: 'Zaur Həsənli', partners: ['beta.again.test'] })).invite);
  assert.equal(zaur.me.address, 'zaurh@alpha.again.test');
  assert.equal(zaur.vault.data.pins[ZAUR], undefined);
  assert.deepEqual(zaur.vault.data.pins['ghost@alpha.again.test'], ghost);
  assert.equal(texts(zaur, KAMRAN).at(-1), 'Welcome back.');

  // Under a different key for the organization, the people trusted there
  // are trusted afresh; partners stay.
  zaur.vault.data.pins['ghost@alpha.again.test'] = ghost;
  forget();
  await assert.rejects(zaur.syncContacts(), /does not know this computer/);
  await zaur.joinAgain();
  zaur.vault.data.kept.me.orgKey = b64(crypto.randomBytes(32));
  await zaur.join((await adminCall('alpha.again.test', 'people/reset', { username: 'zaurh' })).invite);
  assert.equal(zaur.me.address, 'zaurh@alpha.again.test');
  assert.equal(zaur.vault.data.pins['ghost@alpha.again.test'], undefined);
  assert.equal(JSON.stringify(zaur.vault.data.pins[KAMRAN]), kamranPin);
  assert.equal(texts(zaur, KAMRAN).at(-1), 'Welcome back.');
});

// F19: the server made the computer, its answer was lost, and the person went
// back to read before trying the same invite again.
test('an invite whose answer was lost still works after going back and joining again', async () => {
  const tural = await engine('tural');
  await joinAs(tural, 'beta.again.test', 'tural', 'Tural Məmmədov', []);
  const first = tural.me.device;
  const forget = async (device) => {
    tural.vault.data.me.device = device;
    tural.token = null;
    await tural.syncContacts().catch((e) => { assert.match(e.message, /does not know this computer/); });
  };
  await forget(90);
  const request = tural.net.request;
  // What an invite left that was not used goes once the server knows the
  // app again.
  await tural.joinAgain();
  tural.net.request = async (...args) => {
    if (String(args[1]).endsWith('/api/v1/join')) throw new Unreachable('socket hang up');
    return request.apply(tural.net, args);
  };
  await assert.rejects(tural.join('beta.again.test/ABCD-EFGH-IJKL-MNOP-QRST'), /socket hang up/);
  tural.net.request = request;
  await tural.backToKept();
  assert.equal(tural.vault.data.again.pending.domain, 'beta.again.test');
  await forget(first);
  assert.deepEqual([tural.snapshot().unknown, tural.vault.data.again], ['', undefined]);
  await forget(90);
  // With nothing sent, nothing is kept.
  await tural.joinAgain();
  await tural.backToKept();
  assert.equal(tural.vault.data.again, undefined);

  const { invite } = await adminCall('beta.again.test', 'people/reset', { username: 'tural' });
  await tural.joinAgain();
  tural.net.request = async (...args) => {
    const answer = await request.apply(tural.net, args);
    if (String(args[1]).endsWith('/api/v1/join')) throw new Unreachable('socket hang up');
    return answer;
  };
  await assert.rejects(tural.join(invite), /socket hang up/);
  tural.net.request = request;
  await tural.backToKept();
  assert.match(tural.snapshot().unknown, /does not know this computer/);
  // The app is closed and opened in between.
  const vault = await Vault.open(tural.vault.file, async () => tural.vault.key);
  const later = new Engine(vault, tural.net, { label: 'tural', appVersion });
  await later.joinAgain();
  assert.deepEqual(later.snapshot(), { joined: false, kept: { org: 'Beta LLC', domain: 'beta.again.test', empty: true } });
  await later.join(invite);
  assert.deepEqual([later.vault.data.kept, later.vault.data.again], [undefined, undefined]);
  await later.syncContacts();
  assert.equal(later.snapshot().unknown, '');
  assert.ok(later.me.device > first);
  assert.deepEqual(Object.keys(later.vault.data.pins['tural@beta.again.test'].devices).map(Number), [later.me.device], 'one new computer, not two');
});

test('a removed app joins another organization only with nothing from before', async () => {
  // Leyla is removed from Beta, and her app keeps her conversations.
  const leyla = await engine('leyla');
  await joinAs(leyla, 'beta.again.test', 'leyla', 'Leyla Həsənova', []);
  await kamran.syncContacts(true);
  await kamran.sendText('leyla@beta.again.test', 'See you tomorrow.');
  while (await leyla.pollOnce() > 0) { /* drain */ }
  await adminCall('beta.again.test', 'people/remove', { username: 'leyla', erase: false });
  leyla.token = null;
  await assert.rejects(leyla.syncContacts(), /removed you from Mohur/);
  assert.match(leyla.snapshot().removed, /removed you from Mohur/);
  assert.ok(Object.keys(leyla.snapshot().convs).length > 0);
  // A sign-in still under way says nothing about the computer that joins next.
  const slow = await holdSignIn(leyla);
  await leyla.joinAgain();
  const invite = (await adminCall('alpha.again.test', 'people/invite', { username: 'leylah', name: 'Leyla Həsənova', partners: [] })).invite;
  assert.equal((await leyla.previewInvite(invite)).keptFate, 'other');
  await leyla.join(invite);
  slow.release();
  await assert.rejects(slow.late, /removed you from Mohur/);
  const d = leyla.vault.data;
  assert.equal(leyla.me.address, 'leylah@alpha.again.test');
  assert.equal(leyla.snapshot().removed, '');
  assert.deepEqual(d.convs, {});
  assert.deepEqual(Object.keys(d.orgs), ['alpha.again.test']);
  assert.deepEqual(Object.keys(d.pins), ['leylah@alpha.again.test']);
  assert.equal(d.left, undefined);
});

// The attack of S14: a stolen computer removes the person's other one. The
// conversations there are hidden, not lost, and come back once the admin
// gives a new invite, which also ends the stolen one.
test('a computer that a stolen one removed gets its conversations back with a new invite', async () => {
  const stolen = await engine('stolen');
  await joinAs(stolen, 'alpha.again.test', 'sevda', 'Sevda Əliyeva', []);
  const desk = await engine('desk');
  const { code } = await stolen.showCode();
  await desk.askToAdd(code);
  await stolen.codeAnswered();
  await stolen.approveCode();
  await desk.addedYet();
  await desk.syncContacts();
  const rena = await engine('rena');
  await joinAs(rena, 'alpha.again.test', 'rena', 'Rəna Hüseynova', []);
  await rena.sendText('sevda@alpha.again.test', 'kept through it all');
  await desk.pollOnce();
  assert.deepEqual(texts(desk, 'rena@alpha.again.test'), ['kept through it all']);

  await stolen.removeDevice(desk.me.device);
  await assert.rejects(desk.pollOnce(), (e) => e.status === 410);
  assert.match(desk.snapshot().removed, /from another of your computers, stolen\. /);
  assert.deepEqual(desk.snapshot().convs, {});
  assert.ok(desk.snapshot().held > Date.now());
  const person = (await adminCall('alpha.again.test', 'people')).find((p) => p.username === 'sevda');
  assert.deepEqual(person.removed.map((r) => [r.label, r.by]), [['desk', 'stolen']]);

  const { invite } = await adminCall('alpha.again.test', 'people/reset', { username: 'sevda' });
  await desk.joinAgain();
  await desk.join(invite);
  await desk.syncContacts();
  assert.deepEqual(texts(desk, 'rena@alpha.again.test'), ['kept through it all']);
  await rena.syncContacts();
  await rena.sendText('sevda@alpha.again.test', 'welcome back');
  await desk.pollOnce();
  assert.equal(texts(desk, 'rena@alpha.again.test').at(-1), 'welcome back');
  // The stolen one is told by the admin's hand, and deletes everything.
  await assert.rejects(stolen.pollOnce(), (e) => e.status === 410);
  assert.equal(stolen.snapshot().held, 0);
  assert.equal(stolen.vault.data.held, undefined);
});
