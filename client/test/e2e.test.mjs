// End to end, with nothing simulated but the internet: two real Mohur servers
// (mohur-lab), real DNS answers and TLS, and two engines using libsignal.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import https from 'node:https';
import os from 'node:os';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import * as Signal from '@signalapp/libsignal-client';
import { Engine, troubleOf } from '../src/core/engine.mjs';
import { HttpError, Net, Unreachable } from '../src/core/net.mjs';
import { b64, unb64 } from '../src/core/proto.mjs';
import { Vault } from '../src/core/vault.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-e2e-'));
let lab;
let labProc;
let labLog = '';

before(async () => {
  const exe = path.join(tmp, process.platform === 'win32' ? 'mohur-lab.exe' : 'mohur-lab');
  execFileSync('go', ['build', '-o', exe, './cmd/mohur-lab'], { cwd: root, stdio: 'inherit', env: { ...process.env, GOTOOLCHAIN: process.env.GOTOOLCHAIN || 'go1.27.5' } });
  labProc = spawn(exe, ['-dir', path.join(tmp, 'lab'), '-log-all', '-orgs', 'alpha.e2e.test,beta.e2e.test', '-invite', 'alpha.e2e.test:aylin:Aylin Məmmədova', '-invite', 'beta.e2e.test:kamran:Kamran Əliyev',
    '-invite', 'beta.e2e.test:leyla:Leyla Həsənova'], { stdio: ['pipe', 'pipe', 'pipe'] });
  // The servers log every event, as mohurd does. The log is kept to check it
  // later; warnings are still shown.
  labProc.stderr.on('data', (c) => {
    labLog += c;
    for (const line of String(c).split('\n')) if (line && !line.includes('level=INFO')) process.stderr.write(line + '\n');
  });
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

// The version the app gives its server, as the packaged app does.
const appVersion = JSON.parse(fs.readFileSync(path.join(root, 'client', 'package.json'), 'utf8')).version;
// The oldest app the servers take, as the server's own source says.
const oldestApp = fs.readFileSync(path.join(root, 'internal', 'server', 'apps.go'), 'utf8').match(/^const OldestApp = "(\d+\.\d+\.\d+)"$/m)[1];
const updateTo = new RegExp('Update Mohur to ' + oldestApp.replaceAll('.', '\\.') + ' or newer');

const keys = {};
// logs keeps what each engine logged, for a test that fails to say why.
const logs = {};
async function engine(name, version = appVersion, clock = undefined) {
  keys[name] ||= crypto.randomBytes(32);
  const vault = await Vault.open(path.join(tmp, name, 'vault.bin'), async () => keys[name]);
  const net = new Net({ resolver: lab.resolver, extraCA: fs.readFileSync(lab.ca, 'utf8') });
  const log = (m) => (logs[name] ||= []).push(`${new Date().toISOString()} ${m}`);
  return new Engine(vault, net, { label: name + "'s laptop", appVersion: version, clock, ticks: clock, log });
}

let aylin, kamran, fileData;

test('an invite shows the verified organization, then joins once', async () => {
  aylin = await engine('aylin');
  kamran = await engine('kamran');
  const preview = await aylin.previewInvite(lab.invites['aylin@alpha.e2e.test']);
  assert.equal(preview.name, 'Alpha LLC');
  assert.equal(preview.domain, 'alpha.e2e.test');
  // The server makes the device, but its answer never arrives. The same
  // invite again gets the certificate made for this computer's keys.
  let lost = false;
  const request = aylin.net.request.bind(aylin.net);
  aylin.net.request = async (method, url, opts) => {
    const res = await request(method, url, opts);
    if (url.endsWith('/api/v1/join') && !lost) {
      lost = true;
      throw new Error('The request timed out.');
    }
    return res;
  };
  await assert.rejects(aylin.join(lab.invites['aylin@alpha.e2e.test']), /timed out/);
  assert.equal(aylin.joined, false);
  const me = await aylin.join(lab.invites['aylin@alpha.e2e.test']);
  delete aylin.net.request;
  assert.equal(me.address, 'aylin@alpha.e2e.test');
  assert.equal(me.name, 'Aylin Məmmədova');
  assert.equal(aylin.me.device, 1);
  assert.equal(aylin.vault.data.pending, undefined);
  await kamran.join(lab.invites['kamran@beta.e2e.test']);
  const again = await engine('someone-else');
  await assert.rejects(again.join(lab.invites['aylin@alpha.e2e.test']), /expired or was already used/);
});

test('an app older than its server is asked to update, and keeps the invite', async () => {
  // Leyla's invite is used for real later on; an old app must not spend it.
  const old = await engine('leyla-old-app', '0.0.9');
  await assert.rejects(old.join(lab.invites['leyla@beta.e2e.test']), updateTo);
  assert.throws(() => new Engine({ data: null }, null, { appVersion: 'v0.1.0' }), /must look like 0\.1\.0/);

  // A joined app that the server finds too old says so, and recovers once
  // it is new enough again. 0.1.6 knew one device per person, so servers
  // that know several do not take it.
  aylin.appVersion = '0.1.6';
  aylin.token = null;
  await assert.rejects(aylin.api('GET', '/api/v1/contacts'), /too old for your organization's server/);
  assert.match(aylin.snapshot().outdated, updateTo);
  assert.match(aylin.snapshot().outdated, /, then open it again\.$/);
  aylin.appVersion = appVersion;
  await aylin.api('GET', '/api/v1/contacts');
  assert.equal(aylin.snapshot().outdated, '');
});

test('partners appear as contacts with certified devices', async () => {
  await aylin.syncContacts();
  await kamran.syncContacts();
  const snap = aylin.snapshot();
  const k = snap.people.find((p) => p.address === 'kamran@beta.e2e.test');
  assert.ok(k, 'Kamran is in Aylin\'s contacts');
  assert.equal(k.org, 'Beta LLC');
  assert.equal(k.blocked, false);
});

test('a message, its delivery receipt and a reply', async () => {
  await aylin.sendText('kamran@beta.e2e.test', 'Salam, Kamran! Müqaviləni göndərirəm.');
  assert.equal(await kamran.pollOnce(), 1);
  const conv = kamran.snapshot().convs['aylin@alpha.e2e.test'];
  assert.equal(conv.length, 1);
  assert.equal(conv[0].text, 'Salam, Kamran! Müqaviləni göndərirəm.');
  assert.equal(conv[0].dir, 'in');
  assert.equal(await aylin.pollOnce(), 1);
  assert.equal(aylin.snapshot().convs['kamran@beta.e2e.test'][0].status, 'delivered');
  await kamran.sendText('aylin@alpha.e2e.test', 'Aldım, təşəkkürlər.');
  await aylin.pollOnce();
  const back = aylin.snapshot().convs['kamran@beta.e2e.test'];
  assert.equal(back.at(-1).text, 'Aldım, təşəkkürlər.');
});

test('a file arrives whole and is checked before it opens', async () => {
  const data = fileData = crypto.randomBytes(3 * 1024 * 1024 + 17);
  await aylin.sendFile('kamran@beta.e2e.test', { name: 'contract.pdf', type: 'application/pdf', data });
  await kamran.pollOnce();
  const msg = kamran.snapshot().convs['aylin@alpha.e2e.test'].at(-1);
  assert.equal(msg.kind, 'file');
  assert.equal(msg.file.name, 'contract.pdf');
  const opened = await kamran.openFile('aylin@alpha.e2e.test', msg.id);
  assert.ok(opened.data.equals(data));
});

test('an empty file goes too, a name cannot hide its kind, and the sender saves again what it sent', async () => {
  await aylin.sendFile('kamran@beta.e2e.test', { name: 'empty.txt', type: '', data: Buffer.alloc(0) });
  await aylin.sendFile('kamran@beta.e2e.test', { name: 'invoice' + String.fromCodePoint(0x202e) + 'fdp.exe', type: '', data: Buffer.from('MZ') });
  await kamran.pollOnce();
  const got = kamran.snapshot().convs['aylin@alpha.e2e.test'].slice(-2);
  assert.deepEqual(got.map((m) => [m.file.name, m.file.size, m.file.saveable]), [['empty.txt', 0, true], ['invoicefdp.exe', 2, true]]);
  assert.equal((await kamran.openFile('aylin@alpha.e2e.test', got[0].id)).data.length, 0);
  assert.equal((await kamran.openFile('aylin@alpha.e2e.test', got[1].id)).name, 'invoicefdp.exe');

  // Aylin's app kept what it sent, sealed, and opens it with no server.
  const mine = aylin.snapshot().convs['kamran@beta.e2e.test'].filter((m) => m.kind === 'file');
  assert.deepEqual(mine.map((m) => m.file.saveable), [true, true, true]);
  const contract = mine.find((m) => m.file.name === 'contract.pdf');
  const copy = path.join(tmp, 'aylin', 'sent', contract.id);
  const sealed = fs.readFileSync(copy);
  assert.equal(sealed.length, fileData.length + 16);
  assert.equal(sealed.includes(fileData.subarray(4096, 4160)), false, 'the copy holds the file in the clear');
  const api = aylin.api;
  aylin.api = async () => { throw new Error('the server was asked'); };
  try {
    assert.ok((await aylin.openFile('kamran@beta.e2e.test', contract.id)).data.equals(fileData));
    // A copy changed on disk is refused.
    const flipped = Buffer.from(sealed);
    flipped[100] ^= 1;
    fs.writeFileSync(copy, flipped);
    await assert.rejects(aylin.openFile('kamran@beta.e2e.test', contract.id), /copy of this file was changed/);
  } finally {
    fs.writeFileSync(copy, sealed);
    aylin.api = api;
  }
  // A server that names the file oddly is refused before anything is kept.
  aylin.api = async (method, p, opts) => (p.startsWith('/api/v1/blobs') ? { id: '../../vault.bin' } : api.call(aylin, method, p, opts));
  try {
    await assert.rejects(aylin.sendFile('kamran@beta.e2e.test', { name: 'x.txt', type: '', data: Buffer.from('x') }), /did not take the file/);
  } finally {
    aylin.api = api;
  }
  assert.deepEqual(fs.readdirSync(path.join(tmp, 'aylin', 'sent')).sort(), mine.map((m) => m.id).sort());
  assert.ok(fs.existsSync(path.join(tmp, 'aylin', 'vault.bin')));
});

test('many messages both ways, and sessions survive a restart', async () => {
  for (let i = 0; i < 10; i++) {
    await aylin.sendText('kamran@beta.e2e.test', 'a' + i);
    await kamran.sendText('aylin@alpha.e2e.test', 'k' + i);
  }
  // Kamran's app restarts: a new engine over the same encrypted vault file.
  kamran = await engine('kamran');
  assert.equal(kamran.joined, true);
  while (await kamran.pollOnce() > 0) { /* drain */ }
  while (await aylin.pollOnce() > 0) { /* drain */ }
  const k = kamran.snapshot().convs['aylin@alpha.e2e.test'].filter((m) => m.dir === 'in').map((m) => m.text);
  const a = aylin.snapshot().convs['kamran@beta.e2e.test'].filter((m) => m.dir === 'in').map((m) => m.text);
  for (let i = 0; i < 10; i++) {
    assert.ok(k.includes('a' + i), 'kamran got a' + i);
    assert.ok(a.includes('k' + i), 'aylin got k' + i);
  }
});

test('unread messages are counted until read, and the mark survives a restart', async () => {
  const unread = () => kamran.snapshot().people.find((p) => p.address === 'aylin@alpha.e2e.test').unread;
  assert.ok(unread() > 0, 'a new app counts what arrived since it joined');
  assert.equal(await kamran.markRead('aylin@alpha.e2e.test'), true);
  assert.equal(unread(), 0);

  await aylin.sendText('kamran@beta.e2e.test', 'one');
  await aylin.sendText('kamran@beta.e2e.test', 'two');
  while (await kamran.pollOnce() > 0) { /* drain */ }
  assert.equal(unread(), 2);
  // Writing back is not reading: the count stays until the conversation is read.
  await kamran.sendText('aylin@alpha.e2e.test', 'reply');
  assert.equal(unread(), 2);
  assert.equal(await kamran.markRead('aylin@alpha.e2e.test'), true);
  assert.equal(unread(), 0);
  assert.equal(await kamran.markRead('aylin@alpha.e2e.test'), false, 'nothing new to mark');
  kamran = await engine('kamran');
  assert.equal(unread(), 0, 'the mark survives a restart');
  // Unknown and odd addresses change nothing.
  for (const bad of ['nobody@beta.e2e.test', '__proto__', 'constructor', 'toString', '']) {
    assert.equal(await kamran.markRead(bad), false, bad);
  }
  while (await aylin.pollOnce() > 0) { /* drain receipts */ }
});

test("a blocked person's messages are neither kept nor answered", async () => {
  const aylinFor = () => kamran.snapshot().people.find((x) => x.address === 'aylin@alpha.e2e.test');
  // Blocking asks nothing of any server.
  const requests = [];
  const request = kamran.net.request;
  kamran.net.request = (...args) => { requests.push(args[1]); return request.apply(kamran.net, args); };
  await kamran.block('aylin@alpha.e2e.test');
  kamran.net.request = request;
  assert.deepEqual(requests, [], 'blocking reached a server');
  assert.equal(aylinFor().blocked, true);
  // The block is on disk at once, before anything else saves the vault.
  kamran = await engine('kamran');
  assert.equal(aylinFor().blocked, true, 'the block was saved');
  const kept = kamran.snapshot().convs['aylin@alpha.e2e.test'].length;
  await aylin.sendText('kamran@beta.e2e.test', 'while blocked');
  while (await kamran.pollOnce() > 0) { /* drain */ }
  assert.equal(kamran.snapshot().convs['aylin@alpha.e2e.test'].length, kept, 'nothing from a blocked person is kept');
  assert.equal(aylinFor().unread, 0);
  while (await aylin.pollOnce() > 0) { /* drain */ }
  const sent = aylin.snapshot().convs['kamran@beta.e2e.test'].at(-1);
  assert.equal(sent.text, 'while blocked');
  assert.notEqual(sent.status, 'delivered', 'a blocked person gets no receipt');
  await assert.rejects(kamran.sendText('aylin@alpha.e2e.test', 'hello?'), /blocked/);
  await assert.rejects(kamran.sendFile('aylin@alpha.e2e.test', { name: 'a.txt', type: 'text/plain', data: Buffer.from('a') }), /blocked/);

  // The block survives a restart; unblocking finds the keys still in step.
  kamran = await engine('kamran');
  assert.equal(aylinFor().blocked, true);
  kamran.net.request = (...args) => { requests.push(args[1]); return request.apply(kamran.net, args); };
  await kamran.unblock('aylin@alpha.e2e.test');
  kamran.net.request = request;
  assert.deepEqual(requests, [], 'unblocking reached a server');
  assert.equal(aylinFor().blocked, false);
  await aylin.sendText('kamran@beta.e2e.test', 'after the block');
  while (await kamran.pollOnce() > 0) { /* drain */ }
  assert.equal(kamran.snapshot().convs['aylin@alpha.e2e.test'].at(-1).text, 'after the block');
  while (await aylin.pollOnce() > 0) { /* drain */ }
  assert.equal(aylin.snapshot().convs['kamran@beta.e2e.test'].at(-1).status, 'delivered');

  for (const bad of ['', 'nobody', '__proto__', 'Aylin@alpha.e2e.test', 'kamran@beta.e2e.test', 'a'.repeat(301)]) {
    await assert.rejects(kamran.block(bad), undefined, JSON.stringify(bad));
  }
  assert.deepEqual(Object.keys(kamran.vault.data.blocked), []);
});

test('a message is marked read only once it is seen, with when it arrived and when it was read', async () => {
  while (await kamran.pollOnce() > 0) { /* drain */ }
  await kamran.markRead('aylin@alpha.e2e.test');
  while (await aylin.pollOnce() > 0) { /* drain */ }
  const id = await aylin.sendText('kamran@beta.e2e.test', 'Read me when you can.');
  const mine = () => aylin.snapshot().convs['kamran@beta.e2e.test'].find((m) => m.id === id);
  const sentAt = mine().at;
  assert.equal(await kamran.pollOnce(), 1);
  assert.equal(await aylin.pollOnce(), 1);
  assert.equal(mine().status, 'delivered');
  assert.ok(mine().deliveredAt >= sentAt && mine().deliveredAt <= Date.now(), 'delivered between sending and now');
  assert.equal(mine().readAt, undefined);
  // Nothing more goes until Kamran's window shows the conversation.
  assert.equal(await aylin.pollOnce(), 0);
  assert.equal(await kamran.markRead('aylin@alpha.e2e.test'), true);
  assert.equal(await aylin.pollOnce(), 1);
  assert.equal(mine().status, 'read');
  assert.ok(mine().readAt >= mine().deliveredAt && mine().readAt <= Date.now(), 'read between delivery and now');
  // Seen again, nothing more goes; the times hold after a restart.
  assert.equal(await kamran.markRead('aylin@alpha.e2e.test'), false);
  assert.equal(await aylin.pollOnce(), 0);
  const times = [mine().deliveredAt, mine().readAt];
  aylin = await engine('aylin');
  assert.deepEqual([mine().status, mine().deliveredAt, mine().readAt], ['read', ...times]);

  // Someone blocked is not told: a message kept before the block and read
  // while it lasts stays delivered on the sender's side.
  const before = await aylin.sendText('kamran@beta.e2e.test', 'Before the block.');
  while (await kamran.pollOnce() > 0) { /* drain */ }
  while (await aylin.pollOnce() > 0) { /* drain the delivery receipt */ }
  await kamran.block('aylin@alpha.e2e.test');
  const asked = [];
  const api = kamran.api;
  kamran.api = (...args) => { asked.push(args[1]); return api.apply(kamran, args); };
  try {
    assert.equal(await kamran.markRead('aylin@alpha.e2e.test'), true);
  } finally {
    kamran.api = api;
  }
  assert.deepEqual(asked, [], 'a blocked person was told');
  await kamran.unblock('aylin@alpha.e2e.test');
  assert.equal(await kamran.markRead('aylin@alpha.e2e.test'), false);
  assert.equal(await aylin.pollOnce(), 0);
  assert.equal(aylin.snapshot().convs['kamran@beta.e2e.test'].find((m) => m.id === before).status, 'delivered');
});

test('a report goes to the reporter\'s own admin, with a reason and a note only', async () => {
  await kamran.report('aylin@alpha.e2e.test', 'spam', 'Testing the report button.');
  await kamran.report('aylin@alpha.e2e.test', 'other');
  // Bad reports are refused by the app itself, before anything is sent.
  const calls = [];
  const api = kamran.api;
  kamran.api = (...args) => { calls.push(args[1]); return api.apply(kamran, args); };
  try {
    await assert.rejects(kamran.report('aylin@alpha.e2e.test', 'nonsense'), /reason/);
    await assert.rejects(kamran.report('aylin@alpha.e2e.test', 'other', 'x'.repeat(1001)), /1,000/);
    await assert.rejects(kamran.report('kamran@beta.e2e.test', 'spam'), /you/);
    await assert.rejects(kamran.report('not an address', 'spam'));
  } finally {
    kamran.api = api;
  }
  assert.deepEqual(calls, [], 'a refused report reached the server');
});

test('the vault on disk holds no readable message text or keys', async () => {
  const raw = fs.readFileSync(path.join(tmp, 'kamran', 'vault.bin'));
  assert.equal(raw.subarray(0, 4).toString(), 'MHV1');
  assert.equal(raw.includes(Buffer.from('Müqaviləni')), false);
  assert.equal(raw.includes(Buffer.from('kamran@beta.e2e.test')), false);
  const wrongKey = await Vault.open(path.join(tmp, 'kamran', 'vault.bin'), async () => crypto.randomBytes(32)).catch((e) => e);
  assert.ok(wrongKey instanceof Error);
});

test('the servers keep and log no message text, file name or file content', async () => {
  // Everything both servers wrote: databases, stored files and their log.
  const files = [];
  const walk = (dir) => {
    for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
      const p = path.join(dir, e.name);
      if (e.isDirectory()) walk(p);
      else files.push(p);
    }
  };
  walk(path.join(tmp, 'lab'));
  assert.ok(files.some((p) => p.endsWith('.db')), 'found the servers\' databases');
  const secrets = [Buffer.from('Müqaviləni'), Buffer.from('while blocked'), Buffer.from('contract.pdf'), fileData.subarray(4096, 4160), Buffer.from('Testing the report button')];
  // Each also as base64 and base64url at every alignment, as JSON stores bytes.
  const forms = (s) => [s, ...[0, 1, 2].flatMap((o) => {
    const enc = Buffer.concat([Buffer.alloc(o), s]).toString('base64').slice(Math.ceil(o * 8 / 6), Math.floor((o + s.length) * 8 / 6));
    return [Buffer.from(enc), Buffer.from(enc.replace(/\+/g, '-').replace(/\//g, '_'))];
  })];
  const named = (s) => (s.length === 64 ? 'file bytes' : String(s));
  const log = Buffer.from(labLog);
  assert.ok(log.includes('level=INFO'), 'the servers logged their events');
  for (const s of secrets) {
    for (const f of forms(s)) {
      for (const p of files) assert.equal(fs.readFileSync(p).includes(f), false, `${path.relative(tmp, p)} holds ${named(s)}`);
      assert.equal(log.includes(f), false, 'the servers logged ' + named(s));
    }
  }
});

let leyla;
test('a person who joins a partner shows up without waiting for the minute', async () => {
  await aylin.syncContacts();
  assert.equal(aylin.directoryChanged, false);
  leyla = await engine('leyla');
  await leyla.join(lab.invites['leyla@beta.e2e.test']);
  // Beta tells Alpha, which reads Beta again, then wakes its apps: the next
  // mail check of Aylin's app carries a new version, and the app reads the
  // list. Alpha reads a partner again at most once every ten seconds, so a
  // version may come first for what Beta told before Leyla joined, and hers ten
  // seconds later. This waits up to twenty-five, well within the minute.
  const listed = () => aylin.snapshot().people.some((p) => p.address === 'leyla@beta.e2e.test');
  assert.equal(listed(), false);
  for (const end = Date.now() + 25000; !listed() && Date.now() < end;) {
    await aylin.pollOnce();
    if (aylin.directoryChanged) await aylin.syncContacts();
    else await new Promise((r) => setTimeout(r, 100));
  }
  assert.ok(listed(), 'Leyla is listed');
  assert.equal(aylin.directoryChanged, false);
});

test("a certificate not signed by the contact's organization is refused", async () => {
  await aylin.sendText('leyla@beta.e2e.test', 'first');
  await leyla.pollOnce();
  assert.equal(leyla.snapshot().convs['aylin@alpha.e2e.test'][0].text, 'first');
  const before = aylin.vault.data.pins['leyla@beta.e2e.test'];
  // A certificate claiming Leyla but signed by alpha, not beta, is refused.
  const forged = { ...aylin.me.cert, address: 'leyla@beta.e2e.test', issued: before.issued + 100 };
  assert.equal(aylin.acceptCert(forged), 'rejected');
  assert.equal(aylin.vault.data.pins['leyla@beta.e2e.test'].identityKey, before.identityKey);
});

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

test('someone who leaves stays readable but cannot be written to, and their removed app says so and stops', async () => {
  // Rauf joins Beta and is removed before Aylin's app ever lists him.
  const raufInvite = await adminCall('beta.e2e.test', 'people/invite', { username: 'rauf', name: 'Rauf Quliyev', partners: ['alpha.e2e.test'] });
  await (await engine('rauf')).join(raufInvite.invite);
  assert.equal((await adminCall('beta.e2e.test', 'people/remove', { username: 'rauf', erase: false })).left, true);
  // Kamran, her colleague, has her in his list but never writes to her.
  await kamran.syncContacts();
  assert.ok(kamran.snapshot().people.some((x) => x.address === 'leyla@beta.e2e.test'));
  // Leyla writes once more, and her admin removes her before Aylin reads it.
  await leyla.sendText('aylin@alpha.e2e.test', 'My last day today. Goodbye!');
  const removed = await adminCall('beta.e2e.test', 'people/remove', { username: 'leyla', erase: false });
  assert.equal(removed.left, true);
  await aylin.syncContacts(true);
  // Aylin's app keeps only the departures of people it knew.
  assert.deepEqual(Object.keys(aylin.vault.data.left), ['leyla@beta.e2e.test']);
  const today = new Date();
  const on = `${today.getUTCDate()} ${today.toLocaleString('en-GB', { month: 'long', timeZone: 'UTC' })} ${today.getUTCFullYear()}`;
  // What she sent before leaving still opens.
  await aylin.pollOnce();
  const snap = aylin.snapshot();
  const conv = snap.convs['leyla@beta.e2e.test'];
  assert.ok(conv.some((m) => m.dir === 'in' && m.text === 'My last day today. Goodbye!'), 'her last message was opened');
  // Reading it tells her nothing: she is gone.
  const told = [];
  const aylinApi = aylin.api;
  aylin.api = (...args) => { told.push(args[1]); return aylinApi.apply(aylin, args); };
  try {
    assert.equal(await aylin.markRead('leyla@beta.e2e.test'), true);
  } finally {
    aylin.api = aylinApi;
  }
  assert.deepEqual(told, [], 'someone who left was told');
  assert.ok(conv.some((m) => m.dir === 'system' && m.text === `Leyla Həsənova left Beta LLC on ${on}. It was confirmed by beta.e2e.test.`), 'a notice says she left');
  const p = snap.people.find((x) => x.address === 'leyla@beta.e2e.test');
  assert.ok(p && p.left > 0 && p.leftOn === on && p.org === 'Beta LLC', 'she is listed as left');
  await assert.rejects(aylin.sendText('leyla@beta.e2e.test', 'Good luck!'), /Leyla Həsənova left Beta LLC on .*You can still read your conversation/);
  // The device she had stays known, for what she sent before. One Beta
  // certified before she left is taken as well, had the app not seen it, for
  // what she sent from it then (C72); a certificate changed after Beta signed
  // it is refused.
  const pins = aylin.vault.data.pins;
  assert.equal(aylin.acceptCert(leyla.me.cert), 'same');
  const pin = pins['leyla@beta.e2e.test'];
  delete pins['leyla@beta.e2e.test'];
  assert.equal(aylin.acceptCert({ ...leyla.me.cert, issued: Math.floor(Date.now() / 1000) + 60 }), 'rejected');
  assert.equal(aylin.acceptCert(leyla.me.cert), 'new');
  pins['leyla@beta.e2e.test'] = pin;
  // A server that still lists her, with that device, does not bring her back.
  const api = aylin.api;
  aylin.api = async (...args) => {
    const res = await api.apply(aylin, args);
    if (args[1].startsWith('/api/v1/contacts')) res.people.push({ address: 'leyla@beta.e2e.test', name: 'Leyla Həsənova', devices: [leyla.me.cert] });
    return res;
  };
  try { await aylin.syncContacts(); } finally { aylin.api = api; }
  assert.deepEqual(aylin.snapshot().people.filter((x) => x.address === 'leyla@beta.e2e.test').map((x) => x.leftOn), [on]);
  // Kamran never wrote to her: she simply leaves his list, with no notice.
  await kamran.syncContacts();
  assert.ok(Object.hasOwn(kamran.vault.data.left, 'leyla@beta.e2e.test'), 'Kamran knew her and was told');
  assert.equal(kamran.snapshot().people.some((x) => x.address === 'leyla@beta.e2e.test'), false);
  assert.equal(kamran.snapshot().convs['leyla@beta.e2e.test'], undefined);

  // Her own app is told once it signs in, stops, and keeps her conversations.
  leyla.token = null;
  await assert.rejects(leyla.syncContacts(), /Beta LLC removed you from Mohur on .*Your conversations stay on this computer\.$/);
  const mine = leyla.snapshot();
  assert.match(mine.removed, /^Beta LLC removed you from Mohur on /);
  assert.ok(mine.convs['aylin@alpha.e2e.test'].some((m) => m.text === 'first'), 'her conversations stay');
  await assert.rejects(leyla.sendText('aylin@alpha.e2e.test', 'still here?'), /removed you from Mohur/);
  assert.ok(!leyla.snapshot().convs['aylin@alpha.e2e.test'].some((m) => m.text === 'still here?'), 'a message was written after the removal');
  // Opened again, it stays stopped.
  leyla = await engine('leyla');
  assert.match(leyla.snapshot().removed, /removed you from Mohur/);
  await leyla.start();
  const started = leyla.running;
  await leyla.stop();
  assert.ok(!started, 'a removed app started again');
});

test('an organization chooses how long its apps keep messages, and whether a removed app deletes them', async () => {
  const day = 24 * 60 * 60 * 1000;
  const now = Date.now();
  // Aylin's app holds messages of every age; Kamran's, at Beta, one old one.
  const conv = aylin.vault.data.convs['kamran@beta.e2e.test'];
  const kept = conv.length;
  conv.push({ id: 'r1', dir: 'out', kind: 'text', text: 'written 31 days ago', at: now - 31 * day, status: 'delivered' },
    { id: 'r2', dir: 'in', kind: 'text', text: 'arrived 31 days ago', at: now - day, received: now - 31 * day },
    { id: 'r3', dir: 'in', kind: 'text', text: 'dated long ago, arrived today', at: now - 400 * day, received: now });
  aylin.vault.data.convs['nobody@beta.e2e.test'] = [{ id: 'r4', dir: 'system', kind: 'notice', text: 'an old notice', at: now - 90 * day }];
  // A file sent 31 days ago, with the copy Aylin's app kept.
  const oldFile = 'r6' + 'o'.repeat(20);
  const sentDir = path.join(tmp, 'aylin', 'sent');
  const copies = fs.readdirSync(sentDir);
  fs.copyFileSync(path.join(sentDir, copies[0]), path.join(sentDir, oldFile));
  conv.push({ id: oldFile, dir: 'out', kind: 'file', file: { ...conv.find((m) => m.id === copies[0]).file }, at: now - 31 * day, status: 'delivered' });
  aylin.vault.data.outbox.push({ to: 'kamran@beta.e2e.test', payload: { v: 1, kind: 'text', id: 'r5', text: 'waiting 31 days', at: now - 31 * day } });
  kamran.vault.data.convs['aylin@alpha.e2e.test'][0].received = now - 400 * day;

  // Nothing goes until Alpha chooses; then Alpha's apps apply it at once.
  await aylin.syncContacts();
  assert.equal(aylin.snapshot().retention, 0);
  assert.equal(aylin.vault.data.convs['kamran@beta.e2e.test'].length, kept + 4);
  assert.ok(fs.existsSync(path.join(sentDir, oldFile)));
  const view = await adminCall('alpha.e2e.test', 'retention', { days: 30, eraseOnRemoval: false, was: { days: 0, eraseOnRemoval: false } });
  assert.equal(view.days, 30);
  await aylin.syncContacts();
  assert.equal(aylin.snapshot().retention, 30);
  const left = aylin.vault.data.convs['kamran@beta.e2e.test'].map((m) => m.id);
  assert.equal(left.length, kept + 1);
  assert.ok(left.includes('r3') && !left.includes('r1') && !left.includes('r2') && !left.includes(oldFile), left.join(','));
  assert.deepEqual(fs.readdirSync(sentDir).sort(), copies.sort());
  assert.equal(aylin.vault.data.convs['nobody@beta.e2e.test'], undefined);
  assert.equal(aylin.vault.data.outbox.some((item) => item.payload.id === 'r5'), false);
  // A computer 40 days ahead deletes nothing its server does not call old.
  const ahead = await engine('aylin', appVersion, () => Date.now() + 40 * day);
  await ahead.start();
  await ahead.syncContacts();
  await ahead.stop();
  assert.deepEqual(ahead.vault.data.convs['kamran@beta.e2e.test'].map((m) => m.id), left);
  assert.deepEqual(fs.readdirSync(sentDir).sort(), copies.sort());
  assert.ok(Math.abs(ahead.vault.data.time.at - Date.now()) < 60000, 'the server\'s time was not heard');
  // It holds after a restart; Beta's apps follow Beta, not Alpha.
  aylin = await engine('aylin');
  assert.equal(aylin.snapshot().retention, 30);
  await kamran.syncContacts();
  assert.equal(kamran.snapshot().retention, 0);
  assert.equal(kamran.vault.data.convs['aylin@alpha.e2e.test'][0].received, now - 400 * day);

  // A server's odd answer changes nothing.
  for (const odd of [-30, 3, 31, '30', 30.5, null, 1e9]) {
    const api = aylin.api;
    aylin.api = async (...args) => {
      const res = await api.apply(aylin, args);
      if (args[1].startsWith('/api/v1/contacts')) res.retention = odd;
      return res;
    };
    try { await aylin.syncContacts(); } finally { aylin.api = api; }
    assert.equal(aylin.snapshot().retention, 30, String(odd));
  }

  // When Alpha chose so, a removed person's app deletes what it holds.
  const tural = await engine('tural');
  await tural.join((await adminCall('alpha.e2e.test', 'people/invite', { username: 'tural', name: 'Tural Babayev', partners: ['beta.e2e.test'] })).invite);
  await tural.syncContacts();
  await tural.sendText('aylin@alpha.e2e.test', 'See you tomorrow.');
  await tural.sendFile('aylin@alpha.e2e.test', { name: 'agenda.txt', type: '', data: Buffer.from('agenda') });
  assert.equal(fs.readdirSync(path.join(tmp, 'tural', 'sent')).length, 1);
  assert.ok(Object.keys(tural.vault.data.convs).length > 0);
  assert.ok(Object.hasOwn(tural.vault.data.orgs, 'beta.e2e.test'), 'Tural has no partner to forget');
  // Something waiting to go out and a notice, to be erased too.
  tural.vault.data.outbox.push({ to: 'aylin@alpha.e2e.test', payload: { v: 1, kind: 'text', id: 't1', text: 'not sent yet', at: Date.now() } });
  tural.vault.data.notices.push({ at: Date.now() });
  await tural.vault.save();
  await adminCall('alpha.e2e.test', 'retention', { days: 30, eraseOnRemoval: true, was: { days: 30, eraseOnRemoval: false } });
  await adminCall('alpha.e2e.test', 'people/remove', { username: 'tural', erase: true });
  tural.token = null;
  await assert.rejects(tural.syncContacts(), /^Error: Alpha LLC removed you from Mohur on .*as Alpha LLC chose, it deleted your conversations from this computer\.$/);
  assert.deepEqual(fs.readdirSync(path.join(tmp, 'tural', 'sent')), []);
  const gone = await engine('tural');
  const d = gone.vault.data;
  assert.deepEqual([Object.keys(d.convs), d.people, Object.keys(d.pins), d.outbox, d.notices, Object.keys(d.orgs)],
    [[], [], [], [], [], ['alpha.e2e.test']]);
  // No private key of any kind stays: only who it was.
  assert.deepEqual(d.signal, { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 });
  assert.deepEqual(Object.keys(d.me).sort(), ['address', 'device', 'domain', 'joined', 'name', 'orgKey', 'orgName', 'server']);
  assert.match(gone.snapshot().removed, /deleted your conversations/);
  await assert.rejects(gone.syncContacts(), /deleted your conversations/);
  await adminCall('alpha.e2e.test', 'retention', { days: 0, eraseOnRemoval: false, was: { days: 30, eraseOnRemoval: true } });
});

// ── Signed prekeys ──

const DAY = 24 * 60 * 60 * 1000;
let nigar, nigarNow, samir;

async function joinAs(app, domain, username, name, partner) {
  await app.join((await adminCall(domain, 'people/invite', { username, name, partners: [partner] })).invite);
  await app.syncContacts();
}

const texts = (app, from) => (app.snapshot().convs[from] || []).filter((m) => m.dir === 'in').map((m) => m.text);
const bundleOf = async (app, address) => (await app.api('GET', '/api/v1/keys?address=' + encodeURIComponent(address))).bundles[0];

test('the signed pair is replaced every week, and a replaced one opens what was sent to it until no message can name it', async () => {
  nigarNow = Date.now();
  nigar = await engine('nigar', appVersion, () => nigarNow);
  samir = await engine('samir');
  await joinAs(nigar, 'beta.e2e.test', 'nigar', 'Nigar Rzayeva', 'alpha.e2e.test');
  await joinAs(samir, 'alpha.e2e.test', 'samir', 'Samir Quliyev', 'beta.e2e.test');
  const s = nigar.vault.data.signal;
  const held = async () => {
    const h = await nigar.api('GET', '/api/v1/prekeys');
    return [h.signed, h.kyber];
  };

  // Within the week nothing changes. A vault from before this change looks
  // the same: one pair, id 1, and nothing more.
  nigarNow += 6 * DAY;
  await nigar.refreshKeys();
  assert.deepEqual([s.current, s.next, s.retired, Object.keys(s.signed), Object.keys(s.kyber)], [undefined, undefined, undefined, ['1'], ['1']]);
  assert.deepEqual(await held(), [1, 1]);

  // Samir writes while Nigar's app is closed. When it opens after the week,
  // it replaces the pair first and reads Samir's message, sent to the first.
  await samir.sendText('nigar@beta.e2e.test', 'Sent to the first pair.');
  nigarNow += 2 * DAY;
  await nigar.refreshKeys();
  const replacedAt = nigarNow;
  assert.deepEqual([s.current, s.next, s.retired], [2, undefined, [{ id: 1, at: replacedAt }]]);
  assert.deepEqual(await held(), [2, 2]);
  const b = await bundleOf(samir, 'nigar@beta.e2e.test');
  assert.deepEqual([b.signedPreKey.id, b.kyberPreKey.id], [2, 2]);
  assert.equal(b.signedPreKey.pub, b64((await nigar.signed.getSignedPreKey(2)).publicKey().serialize()));
  assert.equal(await nigar.pollOnce(), 1);
  assert.deepEqual(texts(nigar, 'samir@alpha.e2e.test'), ['Sent to the first pair.']);
  assert.ok(s.kyberUsed.some((u) => u.startsWith('1:')), 'the first post-quantum key was used');

  // Someone who starts writing now gets the new pair, which libsignal checks
  // against Nigar's identity key, and Nigar reads it.
  const rena = await engine('rena');
  await joinAs(rena, 'alpha.e2e.test', 'rena', 'Rəna Mustafayeva', 'beta.e2e.test');
  await rena.sendText('nigar@beta.e2e.test', 'Sent to the second pair.');
  assert.equal(await nigar.pollOnce(), 1);
  assert.deepEqual(texts(nigar, 'rena@alpha.e2e.test'), ['Sent to the second pair.']);

  // The first pair stays for 63 days after it was replaced, then goes with
  // what it recorded of the post-quantum key. The second, replaced on the way,
  // stays.
  nigarNow = replacedAt + 63 * DAY;
  await nigar.refreshKeys();
  assert.ok(s.signed[1] && s.kyber[1], 'the first pair went early');
  assert.deepEqual([s.current, s.retired.map((r) => r.id)], [3, [1, 2]]);
  nigarNow += 1;
  await nigar.refreshKeys();
  assert.deepEqual([s.signed[1], s.kyber[1], s.kyberUsed.some((u) => u.startsWith('1:'))], [undefined, undefined, false]);
  await assert.rejects(nigar.signed.getSignedPreKey(1), /signed prekey missing/);
  assert.deepEqual([Boolean(s.signed[2] && s.kyber[2]), s.retired.map((r) => r.id)], [true, [2]]);
  assert.deepEqual(await held(), [3, 3]);
});

test('a sender gives up a session nobody answered for 30 days and starts again from the current pair', async () => {
  let now = Date.now();
  const orxan = await engine('orxan', appVersion, () => now);
  await joinAs(orxan, 'alpha.e2e.test', 'orxan', 'Orxan Abbasov', 'beta.e2e.test');
  const left = async () => (await nigar.api('GET', '/api/v1/prekeys')).count;
  const before = await left();

  // Nigar's app stays closed, so nothing answers Orxan. Each new session
  // spends one of her one-time prekeys.
  await orxan.sendText('nigar@beta.e2e.test', 'First.');
  now += 29 * DAY;
  await orxan.sendText('nigar@beta.e2e.test', 'Second, in the same session.');
  assert.equal(await left(), before - 1);
  now += 2 * DAY;
  await orxan.sendText('nigar@beta.e2e.test', 'Third, in a new session.');
  assert.equal(await left(), before - 2);

  while (await nigar.pollOnce() > 0) { /* drain */ }
  assert.deepEqual(texts(nigar, 'orxan@alpha.e2e.test'), ['First.', 'Second, in the same session.', 'Third, in a new session.']);

  // An answered session goes on, however old.
  while (await orxan.pollOnce() > 0) { /* the receipts answer it */ }
  now += 90 * DAY;
  await orxan.sendText('nigar@beta.e2e.test', 'Fourth, answered long ago.');
  assert.equal(await left(), before - 2);
  assert.equal(await nigar.pollOnce(), 1);
  assert.equal(texts(nigar, 'orxan@alpha.e2e.test').at(-1), 'Fourth, answered long ago.');
});

test('a pair the server did not take is offered again, and a server that lost the pair gets it back', async () => {
  const s = nigar.vault.data.signal;
  const api = nigar.api;
  const posts = [];
  const replacing = (method, apiPath) => method === 'POST' && apiPath === '/api/v1/prekeys';
  let unreachable = true;
  let answer = (h) => h;
  nigar.api = async function (method, apiPath, opts) {
    if (replacing(method, apiPath)) {
      posts.push(opts.body);
      if (unreachable) throw new HttpError(503, 'The server cannot be reached.');
    }
    const res = await api.call(this, method, apiPath, opts);
    return method === 'GET' && apiPath === '/api/v1/prekeys' ? answer(res) : res;
  };
  try {
    // The week ends while the server cannot be reached: the new pair waits
    // and the one in use stays.
    const current = s.current;
    nigarNow += 8 * DAY;
    await assert.rejects(nigar.refreshKeys(), /cannot be reached/);
    const made = s.next;
    assert.deepEqual([made, s.current], [current + 1, current]);
    const kept = [s.signed[made], s.kyber[made]];
    await assert.rejects(nigar.refreshKeys(), /cannot be reached/);
    assert.deepEqual([s.next, s.signed[made], s.kyber[made], s.current], [made, ...kept, current], 'a second try made another pair');

    // Once it can be reached, the server takes exactly that pair.
    unreachable = false;
    await nigar.refreshKeys();
    assert.deepEqual([s.current, s.next, s.retired.at(-1).id], [made, undefined, current]);
    const b = await bundleOf(samir, 'nigar@beta.e2e.test');
    assert.equal(b.signedPreKey.pub, b64(Signal.SignedPreKeyRecord.deserialize(unb64(kept[0])).publicKey().serialize()));
    assert.equal(b.kyberPreKey.pub, b64(Signal.KyberPreKeyRecord.deserialize(unb64(kept[1])).publicKey().serialize()));
    assert.equal(posts.length, 3);

    // A restored copy of the server's database holds the pair before; the
    // app gives the server its current pair again, once.
    const old = (id) => {
      const sp = Signal.SignedPreKeyRecord.deserialize(unb64(s.signed[id]));
      const kp = Signal.KyberPreKeyRecord.deserialize(unb64(s.kyber[id]));
      return {
        signedPreKey: { id, pub: b64(sp.publicKey().serialize()), sig: b64(sp.signature()) },
        kyberPreKey: { id, pub: b64(kp.publicKey().serialize()), sig: b64(kp.signature()) },
      };
    };
    await nigar.api('POST', '/api/v1/prekeys', { body: { preKeys: [], ...old(current) } });
    assert.equal((await bundleOf(samir, 'nigar@beta.e2e.test')).signedPreKey.id, current);
    posts.length = 0;
    await nigar.refreshKeys();
    assert.equal((await bundleOf(samir, 'nigar@beta.e2e.test')).signedPreKey.id, made);
    assert.deepEqual(posts.map((p) => [p.signedPreKey.id, p.kyberPreKey.id]), [[made, made]]);
    await nigar.refreshKeys();
    assert.equal(posts.length, 1, 'a server holding the current pair was given it again');

    // A server from before this change names no pair, and one that names it
    // oddly is not believed: the app sends nothing.
    for (const odd of [{}, { signed: '1', kyber: '1' }, { signed: -1, kyber: 1.5 }, { signed: null, kyber: [made] }]) {
      answer = (h) => ({ count: h.count, ...odd });
      await nigar.refreshKeys();
    }
    assert.equal(posts.length, 1);
    assert.equal(s.current, made);
  } finally {
    nigar.api = api;
  }
});

// S29: an app kept every one-time prekey it ever made. The server now names
// those it holds, and one that libsignal used goes with when it was made.
test('the server names the one-time prekeys it holds, and one used goes from the app', async () => {
  const s = nigar.vault.data.signal;
  await nigar.refreshKeys();
  const held = await nigar.api('GET', '/api/v1/prekeys');
  assert.equal(held.ids.length, held.count);
  assert.ok(held.ids.length >= 20);
  assert.ok(held.ids.every((id) => s.prekeys[id] && s.preKeyAt[id] && s.preKeyAt[id].gone === undefined));

  // Samir starts afresh, as a new session does, and spends one of them.
  const sessions = samir.vault.data.signal.sessions;
  for (const k of Object.keys(sessions)) if (k.startsWith('nigar@beta.e2e.test.')) delete sessions[k];
  await samir.sendText('nigar@beta.e2e.test', 'With a one-time prekey.');
  const used = held.ids[0];
  assert.deepEqual((await nigar.api('GET', '/api/v1/prekeys')).ids, held.ids.slice(1));
  while (await nigar.pollOnce() > 0) { /* drain */ }
  assert.equal(texts(nigar, 'samir@alpha.e2e.test').at(-1), 'With a one-time prekey.');
  assert.deepEqual([s.prekeys[used], s.preKeyAt[used]], [undefined, undefined]);
  assert.ok(held.ids.slice(1).every((id) => s.prekeys[id] && s.preKeyAt[id]));
});

// A wrapped api whose sends get the answers in `answers`, one each, then
// `rest`; 0 means the server cannot be reached, as Net says it
// (Unreachable), and 200 lets the send through.
function sendAnswers(app) {
  const api = app.api;
  const s = { answers: [], rest: 200, tries: 0, restore: () => { app.api = api; } };
  app.api = async function (method, apiPath, opts) {
    if (method === 'POST' && apiPath.startsWith('/api/v1/send?')) {
      s.tries++;
      const how = s.answers.length ? s.answers.shift() : s.rest;
      if (how === 0) throw new Unreachable('connect ECONNREFUSED');
      if (how !== 200) throw new HttpError(how, how === 403 ? 'Refused.' : 'beta.e2e.test could not be reached. Mohur will try again.');
    }
    return api.call(this, method, apiPath, opts);
  };
  return s;
}

test('a code entered on the other screen says which one takes it, and still works there (C11)', async () => {
  // The words name the choice on the first screen as the window shows it.
  const page = fs.readFileSync(path.join(root, 'client', 'src', 'renderer', 'index.html'), 'utf8');
  const choice = (id) => new RegExp(`id="${id}">.*?<strong>([^<]+)</strong>`).exec(page)[1];
  const { code } = await nigar.showCode();
  const { invite } = await adminCall('beta.e2e.test', 'people/invite', { username: 'ulduz', name: 'Ulduz Əhmədova', partners: ['alpha.e2e.test'] });
  const pc = await engine('ulduz');
  await assert.rejects(pc.join(code), (e) => e.message.startsWith('That is a code from another of your computers') && e.message.includes(`"${choice('to-link')}"`));
  await assert.rejects(pc.askToAdd(invite), (e) => e.message.startsWith('That is an invite') && e.message.includes(`"${choice('to-invite')}"`));
  await assert.rejects(pc.addedYet(), /Enter a code first/);
  assert.equal((await nigar.codeAnswered()).state, 'waiting');
  await nigar.cancelCode();
  assert.equal((await pc.join(invite)).address, 'ulduz@beta.e2e.test');
});

test('a message that cannot go yet is tried less and less often, and one the server then refuses is not sent', async () => {
  let now = Date.now();
  const elnur = await engine('elnur', appVersion, () => now);
  await joinAs(elnur, 'alpha.e2e.test', 'elnur', 'Elnur Hüseynov', 'beta.e2e.test');
  const status = (id) => elnur.snapshot().convs['nigar@beta.e2e.test'].find((m) => m.id === id).status;
  const send = sendAnswers(elnur);
  try {
    send.rest = 502;
    const first = await elnur.sendText('nigar@beta.e2e.test', 'Waited.');
    assert.equal(status(first), 'waiting');
    assert.equal(send.tries, 1);

    // Each try encrypts the message again, and libsignal opens one at most
    // 25,000 steps ahead. So tries come 5 seconds after one that failed, then
    // twice as long each time, at most ten minutes apart, whether the server
    // could not deliver it yet or could not be reached.
    for (const [wait, how] of [[5000, 503], [10000, 0], [20000, 502], [40000, 502], [80000, 0], [160000, 502], [320000, 502], [600000, 502], [600000, 0]]) {
      send.rest = how;
      const before = send.tries;
      now += wait - 1;
      await elnur.flushOutbox();
      assert.equal(send.tries, before, `tried ${wait - 1} ms after`);
      now += 1;
      await elnur.flushOutbox();
      assert.equal(send.tries, before + 1, `not tried ${wait} ms after`);
    }
    assert.equal(status(first), 'waiting');

    // The server takes a new message: what waited goes next, without the
    // rest of the wait, and both open, the waiting one after all its tries.
    send.rest = 200;
    const second = await elnur.sendText('nigar@beta.e2e.test', 'Went at once.');
    assert.equal(status(second), 'sent');
    await elnur.flushOutbox();
    assert.equal(status(first), 'sent');
    while (await nigar.pollOnce() > 0) { /* drain */ }
    assert.deepEqual(texts(nigar, 'elnur@alpha.e2e.test').sort(), ['Waited.', 'Went at once.']);

    // A waiting message the server then refuses is not sent, and what waits
    // behind it goes on.
    send.rest = 502;
    const third = await elnur.sendText('nigar@beta.e2e.test', 'Refused later.');
    // Their own five seconds begin again, however long the first one waited.
    now += 1000;
    const fourth = await elnur.sendText('nigar@beta.e2e.test', 'Behind it.');
    send.answers = [403];
    send.rest = 200;
    const tried = send.tries;
    now += 4999;
    await elnur.flushOutbox();
    assert.equal(send.tries, tried, 'tried before five seconds were over');
    now += 1;
    await elnur.flushOutbox();
    assert.deepEqual([status(third), status(fourth), elnur.vault.data.outbox.length], ['failed', 'sent', 0]);
  } finally {
    send.restore();
  }
});

test('a message for an organization that cannot take it yet holds up no one else\'s, and those behind it for the same person keep their order', async () => {
  let now = Date.now();
  const ilkin = await engine('ilkin', appVersion, () => now);
  await joinAs(ilkin, 'alpha.e2e.test', 'ilkin', 'İlkin Rzayev', 'beta.e2e.test');
  const toNigar = 'nigar@beta.e2e.test';
  const toSamir = 'samir@alpha.e2e.test';
  const status = (to, id) => ilkin.snapshot().convs[to].find((m) => m.id === id).status;
  const api = ilkin.api;
  let serverDown = true;
  let betaWaits = false;
  const tries = [];
  ilkin.api = async function (method, apiPath, opts) {
    if (method === 'POST' && apiPath.startsWith('/api/v1/send?')) {
      const to = opts.body.envelopes[0].to;
      tries.push(to);
      if (serverDown) throw new Unreachable('connect ECONNREFUSED');
      if (betaWaits && to === toNigar) throw new HttpError(503, 'Beta LLC (beta.e2e.test) runs an older version of Mohur. Your message waits until its admin updates Mohur.');
    }
    return api.call(this, method, apiPath, opts);
  };
  try {
    const n1 = await ilkin.sendText(toNigar, 'First for Nigar.');
    const n2 = await ilkin.sendText(toNigar, 'Second for Nigar.');
    const s1 = await ilkin.sendText(toSamir, 'For Samir, next door.');
    assert.deepEqual([status(toNigar, n1), status(toNigar, n2), status(toSamir, s1)], ['waiting', 'waiting', 'waiting']);
    // While the server cannot be reached, a pass stops at its first try.
    tries.length = 0;
    now += 60 * 60 * 1000;
    await ilkin.flushOutbox();
    assert.deepEqual(tries, [toNigar]);

    // The server is back, but Beta cannot take mail yet: Samir's goes, and
    // Nigar's second is not tried ahead of her first.
    serverDown = false;
    betaWaits = true;
    tries.length = 0;
    now += 60 * 60 * 1000;
    await ilkin.flushOutbox();
    assert.deepEqual(tries, [toNigar, toSamir]);
    assert.deepEqual([status(toNigar, n1), status(toNigar, n2), status(toSamir, s1)], ['waiting', 'waiting', 'sent']);
    assert.deepEqual(ilkin.vault.data.outbox.map((i) => i.payload.id), [n1, n2]);
    while (await samir.pollOnce() > 0) { /* drain */ }
    assert.equal(texts(samir, 'ilkin@alpha.e2e.test').at(-1), 'For Samir, next door.');

    // Not before the wait is over; then both go, in order.
    betaWaits = false;
    tries.length = 0;
    await ilkin.flushOutbox();
    assert.deepEqual(tries, [], 'tried again before the wait was over');
    now += 60 * 60 * 1000;
    await ilkin.flushOutbox();
    assert.deepEqual([status(toNigar, n1), status(toNigar, n2), ilkin.vault.data.outbox.length], ['sent', 'sent', 0]);
    while (await nigar.pollOnce() > 0) { /* drain */ }
    assert.deepEqual(texts(nigar, 'ilkin@alpha.e2e.test'), ['First for Nigar.', 'Second for Nigar.']);
  } finally {
    ilkin.api = api;
  }
});

test('while its server cannot be reached the app sends nothing, and once it can, what waited goes at once', async () => {
  // The app's clock stands still here, so only reaching the server again can
  // end the wait after a failed try.
  const now = Date.now();
  const zaur = await engine('zaur', appVersion, () => now);
  await joinAs(zaur, 'alpha.e2e.test', 'zaur', 'Zaur Kərimov', 'beta.e2e.test');
  const status = (id) => zaur.snapshot().convs['nigar@beta.e2e.test'].find((m) => m.id === id).status;
  const send = sendAnswers(zaur);
  const api = zaur.api;
  let down = true;
  let inboxTries = 0;
  zaur.api = async function (method, apiPath, opts) {
    if (apiPath.startsWith('/api/v1/inbox')) {
      inboxTries++;
      if (down) throw new Unreachable('connect ECONNREFUSED');
    }
    return api.call(this, method, apiPath, opts);
  };
  const until = async (ok, ms) => {
    for (const end = Date.now() + ms; !ok(); await new Promise((r) => setTimeout(r, 20))) {
      if (Date.now() > end) throw new Error('timed out');
    }
  };
  try {
    send.rest = 0;
    const id = await zaur.sendText('nigar@beta.e2e.test', 'Written offline.');
    assert.equal(status(id), 'waiting');

    // The loop finds the server cannot be reached and tries no send.
    await zaur.start();
    await until(() => inboxTries > 0, 5000);
    // The failed try set a wait that this clock never ends.
    await zaur.flushOutbox();
    assert.equal(send.tries, 1, 'a send was tried while the server could not be reached');

    down = false;
    send.rest = 200;
    await until(() => status(id) === 'sent', 15000);
    assert.equal(send.tries, 2);
    while (await nigar.pollOnce() > 0) { /* drain */ }
    assert.equal(texts(nigar, 'zaur@alpha.e2e.test').at(-1), 'Written offline.');
  } finally {
    await zaur.stop();
    send.restore();
  }
});

// C32: receipts were sent from memory after the acknowledgement, so a
// connection lost at the acknowledgement lost them, and the batch that came
// again was all duplicates, which get none.
test('a lost acknowledgement loses no receipt, and the batch that comes again makes no second one', async () => {
  while (await samir.pollOnce() > 0) { /* drain */ }
  while (await nigar.pollOnce() > 0) { /* drain */ }
  const id = await nigar.sendText('samir@alpha.e2e.test', 'Did this arrive?');
  const mine = () => nigar.snapshot().convs['samir@alpha.e2e.test'].find((m) => m.id === id);
  const api = samir.api;
  let acks = 0;
  let sends = 0;
  samir.api = async function (method, apiPath, opts) {
    if (apiPath === '/api/v1/inbox/ack' && acks++ === 0) throw new Unreachable('socket hang up');
    if (apiPath.startsWith('/api/v1/send?')) sends++;
    return api.call(this, method, apiPath, opts);
  };
  try {
    await assert.rejects(samir.pollOnce(), Unreachable);
    assert.equal(sends, 0, 'a receipt went before the acknowledgement');
    const queued = () => samir.vault.data.outbox.map((i) => [i.to, i.payload.kind, i.payload.ids]);
    assert.deepEqual(queued(), [['nigar@beta.e2e.test', 'receipt', [id]]]);
    // The server sends the batch again: it is acknowledged now, and the
    // receipt waiting already is the only one.
    assert.equal(await samir.pollOnce(), 1);
    assert.equal(acks, 2);
    assert.deepEqual(queued(), [['nigar@beta.e2e.test', 'receipt', [id]]]);
    await samir.flushOutbox();
    assert.deepEqual([queued(), sends], [[], 1]);
    assert.equal(await nigar.pollOnce(), 1);
    assert.equal(mine().status, 'delivered');
    assert.equal(await samir.pollOnce(), 0, 'the batch came a third time');
  } finally {
    samir.api = api;
  }
});

test('a partner between devices stays readable, and can be written to again once they join on a new computer', async () => {
  const elvin = await engine('elvin');
  await joinAs(elvin, 'beta.e2e.test', 'elvin', 'Elvin Nəsirov', 'alpha.e2e.test');
  await aylin.syncContacts(true);
  await elvin.sendText('aylin@alpha.e2e.test', 'My laptop is acting up.');
  while (await aylin.pollOnce() > 0) { /* drain */ }
  const sent = elvin.vault.data.convs['aylin@alpha.e2e.test'].at(-1);
  assert.deepEqual(texts(aylin, 'elvin@beta.e2e.test'), ['My laptop is acting up.'], JSON.stringify({ sent: sent.status, aylin: (logs.aylin || []).slice(-5) }));

  // New device takes Elvin out of the directory until he joins again. The
  // conversation stays, to be read, and says why nothing can be sent.
  const reset = await adminCall('beta.e2e.test', 'people/reset', { username: 'elvin' });
  await aylin.syncContacts(true);
  const shown = () => aylin.snapshot().people.find((x) => x.address === 'elvin@beta.e2e.test');
  assert.equal(shown() && shown().away, true, 'the conversation is still listed');
  assert.equal(shown().left, 0);
  assert.equal(shown().name, 'Elvin Nəsirov');
  assert.deepEqual(texts(aylin, 'elvin@beta.e2e.test'), ['My laptop is acting up.']);

  // On his new computer he is listed again, and can be written to. It has
  // nothing from before, and his old one deletes what it holds once it
  // connects, as the privacy page says (C40).
  const next = await engine('elvin-new');
  await next.join(reset.invite);
  assert.deepEqual(next.vault.data.convs, {});
  await assert.rejects(elvin.pollOnce(), (e) => e.status === 410);
  assert.deepEqual(elvin.vault.data.convs, {});
  assert.equal(elvin.vault.data.held, undefined);
  assert.equal(elvin.snapshot().held, 0);
  assert.match(elvin.snapshot().removed, /^This computer was removed from your Mohur account on .*, and it deleted your conversations from this computer\.$/);
  await aylin.syncContacts(true);
  assert.equal(shown().away, false);
  await aylin.sendText('elvin@beta.e2e.test', 'Welcome back.');
  await next.syncContacts(true);
  while (await next.pollOnce() > 0) { /* drain */ }
  assert.deepEqual(texts(next, 'aylin@alpha.e2e.test'), ['Welcome back.']);
});

// C101: an app that does not trust its server's certificate says so, and
// does not wait for it as for the network.
test('a server certificate this computer does not trust is told apart from the network', async () => {
  const bare = new Net({ resolver: lab.resolver });
  await assert.rejects(bare.request('POST', aylin.url('/api/v1/session/challenge'), { body: {} }),
    (e) => e instanceof Unreachable && e.code !== '' && troubleOf(e).kind === 'certificate');
});

// S64: Node takes further authorities from NODE_EXTRA_CA_CERTS, and checks no
// certificate at all with NODE_TLS_REJECT_UNAUTHORIZED=0. The app takes neither.
test('no setting of Node’s makes the app trust a server that this computer does not', async () => {
  const url = aylin.url('/api/v1/session/challenge');
  const script = `
    import https from 'node:https';
    import { Net, Unreachable } from ${JSON.stringify(new URL('../src/core/net.mjs', import.meta.url).href)};
    const [url, resolver] = process.argv.slice(1);
    const net = new Net({ resolver });
    const node = await new Promise((r) => https.get(url, { lookup: net.lookup }, () => r('taken')).on('error', (e) => r(e.code)));
    const app = await net.request('GET', url).then(() => 'taken', (e) => (e instanceof Unreachable ? e.code : 'taken'));
    console.log(JSON.stringify({ node, app }));
    process.exit();`;
  const ask = (env) => JSON.parse(execFileSync(process.execPath, ['--input-type=module', '-e', script, url, lab.resolver], { encoding: 'utf8', env: { ...process.env, ...env }, stdio: ['ignore', 'pipe', 'ignore'] }));
  const plain = ask({});
  assert.equal(plain.node, plain.app);
  assert.notEqual(plain.app, 'taken');
  for (const env of [{ NODE_EXTRA_CA_CERTS: lab.ca }, { NODE_TLS_REJECT_UNAUTHORIZED: '0' }]) {
    assert.deepEqual(ask(env), { node: 'taken', app: plain.app }, Object.keys(env)[0]);
  }
});
