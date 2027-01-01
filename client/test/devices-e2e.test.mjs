// Several devices per person, end to end: two real Mohur servers (mohur-lab),
// real DNS answers and TLS, and an engine with libsignal on each computer.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import * as Signal from '@signalapp/libsignal-client';
import { Engine } from '../src/core/engine.mjs';
import { HttpError, Net, Unreachable } from '../src/core/net.mjs';
import { b64 } from '../src/core/proto.mjs';
import { Vault } from '../src/core/vault.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-devices-'));
let lab;
let labProc;

before(async () => {
  const exe = path.join(tmp, process.platform === 'win32' ? 'mohur-lab.exe' : 'mohur-lab');
  execFileSync('go', ['build', '-o', exe, './cmd/mohur-lab'], { cwd: root, stdio: 'inherit', env: { ...process.env, GOTOOLCHAIN: process.env.GOTOOLCHAIN || 'go1.27.5' } });
  labProc = spawn(exe, ['-dir', path.join(tmp, 'lab'), '-orgs', 'alpha.devices.test,beta.devices.test',
    '-invite', 'alpha.devices.test:aylin:Aylin Məmmədova', '-invite', 'alpha.devices.test:nigar:Nigar Quliyeva', '-invite', 'beta.devices.test:kamran:Kamran Əliyev'], { stdio: ['pipe', 'pipe', 'pipe'] });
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

// engine is the app on the computer of this name; asked for again, the same
// computer started again, with what it kept.
const vaultKeys = new Map();
async function engine(name) {
  if (!vaultKeys.has(name)) vaultKeys.set(name, crypto.randomBytes(32));
  const key = vaultKeys.get(name);
  const vault = await Vault.open(path.join(tmp, name, 'vault.bin'), async () => key);
  const net = new Net({ resolver: lab.resolver, extraCA: fs.readFileSync(lab.ca, 'utf8') });
  return new Engine(vault, net, { label: name.toUpperCase(), appVersion });
}

// addComputer adds a new computer to the account of the one that shows the
// code, as the person does: both screens show the same number, then Add.
async function addComputer(from, name) {
  const pc = await engine(name);
  const { code } = await from.showCode();
  const asked = await pc.askToAdd(code);
  assert.deepEqual(await pc.addedYet(), { state: 'waiting' });
  const shown = await from.codeAnswered();
  assert.equal(shown.state, 'asked');
  assert.equal(shown.label, name.toUpperCase());
  assert.equal(shown.number, asked.number);
  await from.approveCode();
  const added = await pc.addedYet();
  assert.equal(added.state, 'added');
  assert.equal(added.address, from.me.address);
  await pc.syncContacts();
  return pc;
}

// sendRaw encrypts a payload with a computer's own keys and sends it as its
// app would, so a test can send what no app sends.
async function sendRaw(from, to, toDevice, payload) {
  const json = Buffer.from(JSON.stringify(payload));
  const padded = Buffer.alloc(Math.ceil((json.length + 1) / 160) * 160);
  json.copy(padded);
  padded[json.length] = 0x80;
  const ct = await Signal.signalEncrypt(padded, Signal.ProtocolAddress.new(to, toDevice), Signal.ProtocolAddress.new(from.me.address, from.me.device),
    from.sessions, from.identity, new Date());
  await from.api('POST', '/api/v1/send', { body: { envelopes: [{ to, toDevice, type: ct.type(), body: b64(ct.serialize()) }] } });
}

const AYLIN = 'aylin@alpha.devices.test';
const KAMRAN = 'kamran@beta.devices.test';
const NIGAR = 'nigar@alpha.devices.test';
const convOf = (e, address) => e.snapshot().convs[address] || [];
const texts = (e, address) => convOf(e, address).map((m) => `${m.dir}:${m.text ?? m.file?.name}`);
const devicesOf = (e, address) => Object.keys(e.vault.data.pins[address].devices).map(Number);

// heard waits until the server of e's person lists device id of address, or
// no longer does. The app is told nothing of it. One ask may join a read of
// a partner's list that began before the change, and give the list from then.
async function heard(e, address, id, listed) {
  for (const end = Date.now() + 15000; ; await new Promise((r) => setTimeout(r, 50))) {
    const { people } = await e.api('GET', '/api/v1/contacts');
    if (people.find((p) => p.address === address).devices.some((d) => d.device === id) === listed) return;
    if (Date.now() > end) throw new Error('the server did not hear of the change');
  }
}

let laptop, desktop, kamran, nigar;

test('a computer is added with a code shown on one the person uses, once both show the same number', async () => {
  laptop = await engine('laptop');
  kamran = await engine('kamran');
  nigar = await engine('nigar');
  await laptop.join(lab.invites[AYLIN]);
  await kamran.join(lab.invites[KAMRAN]);
  await nigar.join(lab.invites[NIGAR]);
  await laptop.syncContacts();
  await kamran.syncContacts();

  desktop = await addComputer(laptop, 'desktop');
  assert.equal(desktop.me.device, 2);
  assert.equal(desktop.me.name, 'Aylin Məmmədova');
  await assert.rejects(desktop.askToAdd('alpha.devices.test/ABCD-EFGH-IJKL-MNOP'), /already joined/);
  await assert.rejects(desktop.addedYet(), /already joined/);
  await laptop.syncContacts();
  assert.deepEqual(devicesOf(laptop, AYLIN), [1, 2]);
  assert.deepEqual(devicesOf(desktop, AYLIN), [1, 2]);
  // The computer that approved, and the one added, have nothing to be told.
  assert.deepEqual(laptop.snapshot().added, []);
  assert.deepEqual(desktop.snapshot().added, []);
  const { devices } = await desktop.ownDevices();
  assert.deepEqual(devices.map((d) => [d.id, d.label, d.addedBy, d.this]), [[1, 'LAPTOP', 0, false], [2, 'DESKTOP', 1, true]]);
});

test('a message reaches each of the person\'s devices, and the sender\'s other devices show it as sent', async () => {
  await kamran.syncContacts(true);
  assert.deepEqual(devicesOf(kamran, AYLIN), [1, 2]);
  await kamran.sendText(AYLIN, 'to both of your computers');
  await laptop.pollOnce();
  // The laptop's receipt goes to Kamran alone: no copy of it comes here.
  assert.equal(await desktop.pollOnce(), 1);
  assert.deepEqual(texts(laptop, KAMRAN), ['in:to both of your computers']);
  assert.deepEqual(texts(desktop, KAMRAN), ['in:to both of your computers']);

  await laptop.sendText(KAMRAN, 'from the laptop');
  await desktop.pollOnce();
  assert.deepEqual(texts(desktop, KAMRAN), ['in:to both of your computers', 'out:from the laptop']);
  const copy = convOf(desktop, KAMRAN)[1];
  assert.equal(copy.status, 'sent');
  assert.equal(copy.id, convOf(laptop, KAMRAN)[1].id);

  // Kamran's receipt reaches both of Aylin's computers.
  await kamran.pollOnce();
  assert.deepEqual(texts(kamran, AYLIN), ['out:to both of your computers', 'in:from the laptop']);
  await laptop.pollOnce();
  await desktop.pollOnce();
  assert.equal(convOf(laptop, KAMRAN)[1].status, 'delivered');
  assert.equal(convOf(desktop, KAMRAN)[1].status, 'delivered');
  // Both of Aylin's computers sent a receipt; the first one counts.
  await kamran.pollOnce();
  assert.equal(convOf(kamran, AYLIN)[0].status, 'delivered');

  // A file sent from one computer can be saved on the other, from the server.
  const data = crypto.randomBytes(5000);
  await desktop.sendFile(KAMRAN, { name: 'plan.pdf', type: 'application/pdf', data });
  await kamran.pollOnce();
  await laptop.pollOnce();
  const sent = convOf(laptop, KAMRAN).at(-1);
  assert.equal(sent.dir, 'out');
  assert.equal(sent.file.saveable, true);
  assert.deepEqual((await laptop.openFile(KAMRAN, sent.id)).data, data);
  assert.deepEqual((await desktop.openFile(KAMRAN, sent.id)).data, data);
  assert.deepEqual((await kamran.openFile(AYLIN, convOf(kamran, AYLIN).at(-1).id)).data, data);
});

test('what is read or blocked on one computer is so on the others', async () => {
  await kamran.sendText(AYLIN, 'read me once');
  await laptop.pollOnce();
  await desktop.pollOnce();
  const unread = (e) => e.snapshot().people.find((p) => p.address === KAMRAN).unread;
  assert.ok(unread(laptop) > 0);
  assert.ok(unread(desktop) > 0);
  assert.equal(await laptop.markRead(KAMRAN), true);
  await desktop.pollOnce();
  assert.equal(unread(desktop), 0);
  assert.equal(await desktop.markRead(KAMRAN), false, 'what was read on the laptop is read here');
  await kamran.pollOnce();
  assert.equal(convOf(kamran, AYLIN).at(-1).status, 'read');

  const blocked = (e) => e.snapshot().people.find((p) => p.address === KAMRAN).blocked;
  // Blocking tells the person's other computer alone, encrypted: no server
  // is told whom.
  const asked = [];
  const request = desktop.net.request;
  desktop.net.request = (...args) => { asked.push(args); return request.apply(desktop.net, args); };
  await desktop.block(KAMRAN);
  desktop.net.request = request;
  assert.ok(asked.length > 0);
  for (const [, url, opts] of asked) {
    assert.ok(['/api/v1/send', '/api/v1/keys'].includes(new URL(url).pathname), url);
    assert.ok(((opts.body && opts.body.envelopes) || []).every((env) => env.to === AYLIN));
    assert.equal(JSON.stringify([url, opts.body]).includes(KAMRAN.split('@')[0]), false);
  }
  await laptop.pollOnce();
  assert.equal(blocked(laptop), true);
  await laptop.unblock(KAMRAN);
  await desktop.pollOnce();
  assert.equal(blocked(desktop), false);
});

test('what is deleted for oneself on one computer goes from the others, and the partner keeps it', async () => {
  const texts = (e, who) => convOf(e, who).map((m) => m.text);
  await laptop.sendText(KAMRAN, 'for the wrong one');
  await kamran.sendText(AYLIN, 'what was that');
  for (const e of [laptop, desktop, kamran]) await e.pollOnce();
  const kept = texts(kamran, AYLIN);
  for (const e of [laptop, desktop]) assert.deepEqual(texts(e, KAMRAN).slice(-2), ['for the wrong one', 'what was that']);
  // As with a block, no server is told what was deleted, nor in which
  // conversation.
  const asked = [];
  const request = desktop.net.request;
  desktop.net.request = (...args) => { asked.push(args); return request.apply(desktop.net, args); };
  const [mine, theirs] = convOf(desktop, KAMRAN).slice(-2);
  assert.equal(await desktop.deleteForMe(KAMRAN, mine.id, true), true);
  assert.equal(await desktop.deleteForMe(KAMRAN, theirs.id, false), true);
  await desktop.queue;
  desktop.net.request = request;
  assert.equal(asked.filter(([, url]) => new URL(url).pathname === '/api/v1/send').length, 2);
  for (const [, url, opts] of asked) {
    assert.ok(((opts.body && opts.body.envelopes) || []).every((env) => env.to === AYLIN));
    for (const known of [KAMRAN.split('@')[0], mine.id, theirs.id]) assert.equal(JSON.stringify([url, opts.body]).includes(known), false);
  }
  for (const e of [laptop, kamran]) await e.pollOnce();
  for (const e of [laptop, desktop]) assert.ok(!texts(e, KAMRAN).some((text) => ['for the wrong one', 'what was that'].includes(text)));
  assert.deepEqual(texts(kamran, AYLIN), kept);
});

test('what another of one\'s devices passes on must name someone else, and be one of the kinds it passes on', async () => {
  const before = JSON.stringify(laptop.vault.data.convs);
  const blockedBefore = JSON.stringify(laptop.vault.data.blocked || {});
  const at = Date.now();
  const firstIn = convOf(laptop, KAMRAN).find((m) => m.dir === 'in').id;
  const ownSent = convOf(laptop, KAMRAN).find((m) => m.dir === 'out').id;
  const odd = {
    'a copy of a message already here': { v: 1, kind: 'text', id: ownSent, text: 'changed', at, to: KAMRAN },
    'a read mark older than the one here': { v: 1, kind: 'seen', id: 'seen-older-000000', to: KAMRAN, ids: [firstIn], at },
    'a copy to oneself': { v: 1, kind: 'text', id: 'copy-to-self-000', text: 'me', at, to: AYLIN },
    'a copy to no one': { v: 1, kind: 'text', id: 'copy-to-none-0000', text: 'x', at },
    'a copy to a made-up address': { v: 1, kind: 'text', id: 'copy-to-bad-00000', text: 'x', at, to: 'not an address' },
    'a block of oneself': { v: 1, kind: 'block', id: 'block-self-000000', to: AYLIN, on: true, at },
    'a block that says neither': { v: 1, kind: 'block', id: 'block-odd-0000000', to: KAMRAN, on: 'yes', at },
    'a file whose file is not attached': { v: 1, kind: 'file', id: 'file-no-blob-0000', at, to: KAMRAN, file: { blob: 'not-sent-with-it-000', name: 'x', type: 'x', size: 1, key: 'k', iv: 'i', sha256: 's' } },
    'a deleting that says neither side': { v: 1, kind: 'delete', id: 'delete-odd-000000', to: KAMRAN, of: firstIn, at },
    'a deleting in a conversation with oneself': { v: 1, kind: 'delete', id: 'delete-self-00000', to: AYLIN, of: firstIn, mine: false, at },
    'a receipt': { v: 1, kind: 'receipt', id: 'receipt-own-00000', ids: [], at, to: KAMRAN },
    'a kind it does not know': { v: 1, kind: 'wipe', id: 'unknown-kind-0000', at, to: KAMRAN },
  };
  for (const payload of Object.values(odd)) await sendRaw(desktop, AYLIN, 1, payload);
  assert.equal(await laptop.pollOnce(), Object.keys(odd).length);
  assert.equal(JSON.stringify(laptop.vault.data.convs), before, 'something that was passed on was kept');
  assert.equal(JSON.stringify(laptop.vault.data.blocked || {}), blockedBefore);
  assert.equal(laptop.snapshot().convs[AYLIN], undefined, 'a conversation with oneself');
  assert.equal(laptop.snapshot().people.find((p) => p.address === KAMRAN).unread, 0, 'the read mark moved back');
});

test('another computer added is told of on the person\'s other one, and in the partner\'s conversation', async () => {
  const third = await addComputer(desktop, 'third');
  assert.equal(third.me.device, 3);
  await laptop.syncContacts();
  await desktop.syncContacts();
  const [notice] = laptop.snapshot().added;
  assert.equal(notice.device, 3);
  assert.deepEqual(desktop.snapshot().added, [], 'the computer that approved it');
  assert.deepEqual(third.snapshot().added, []);
  await kamran.syncContacts(true);
  assert.deepEqual(devicesOf(kamran, AYLIN), [1, 2, 3]);
  assert.equal(convOf(kamran, AYLIN).at(-1).text, 'Aylin Məmmədova added a device. It was confirmed by alpha.devices.test.');

  // A colleague who wrote to all three has the third removed under her; her
  // next message is told the devices changed, reads them again and goes.
  await nigar.syncContacts();
  await nigar.sendText(AYLIN, 'to all three');
  assert.deepEqual(devicesOf(nigar, AYLIN), [1, 2, 3]);

  // Removed from another of hers, the third computer stops at once and hides
  // what it holds.
  await kamran.sendText(AYLIN, 'all three');
  await third.pollOnce();
  assert.deepEqual(texts(third, KAMRAN), ['in:all three']);
  await laptop.removeDevice(3);
  assert.deepEqual(laptop.snapshot().added, [], 'the notice outlived the device');
  await assert.rejects(third.pollOnce(), (e) => e instanceof HttpError && e.status === 410);
  const gone = third.snapshot();
  assert.match(gone.removed, /^This computer was removed from your Mohur account on \d+ \w+ \d{4}, from another of your computers, LAPTOP\. .*tell your admin/);
  assert.ok(gone.held > Date.now() + 6 * 24 * 60 * 60 * 1000);
  assert.deepEqual(gone.convs, {});
  assert.deepEqual(gone.people, []);
  await assert.rejects(third.sendText(KAMRAN, 'still here?'), /removed from your Mohur account/);
  const after = await nigar.sendText(AYLIN, 'after one went');
  assert.equal(convOf(nigar, AYLIN).find((m) => m.id === after).status, 'sent');
  assert.deepEqual(devicesOf(nigar, AYLIN), [1, 2]);
  await laptop.pollOnce();
  assert.deepEqual(texts(laptop, NIGAR), ['in:to all three', 'in:after one went']);

  // The others stop writing to it.
  await kamran.syncContacts(true);
  assert.deepEqual(devicesOf(kamran, AYLIN), [1, 2]);
  assert.deepEqual(kamran.vault.data.pins[AYLIN].gone[3] !== undefined, true);
  await kamran.sendText(AYLIN, 'two again');
  await desktop.pollOnce();
  assert.equal(texts(desktop, KAMRAN).at(-1), 'in:two again');
  await desktop.sendText(KAMRAN, 'and back');
  await laptop.pollOnce();
  assert.equal(texts(laptop, KAMRAN).at(-1), 'out:and back');
});

test('a code works once, only for this organization, and nothing is added without the person\'s Add', async () => {
  const someone = await engine('someone');
  await assert.rejects(someone.askToAdd('alpha.devices.test/ABCD'), /does not look like a code from Mohur/);
  await assert.rejects(someone.addedYet(), /Enter a code first/);

  // A code for one organization is not taken by another's server.
  const { code } = await laptop.showCode();
  const elsewhere = code.replace('alpha.devices.test', 'beta.devices.test');
  await assert.rejects(someone.askToAdd(elsewhere), /expired or was already used|not for this organization/);

  // Someone who spends the code first gets a number the person does not see
  // on their new computer, which is refused; the person cancels.
  const eve = await engine('eve');
  const theirs = await eve.askToAdd(code);
  const real = await engine('real');
  await assert.rejects(real.askToAdd(code), /expired or was already used/);
  const shown = await laptop.codeAnswered();
  assert.equal(shown.label, 'EVE');
  assert.equal(shown.number, theirs.number);
  await laptop.cancelCode();
  await assert.rejects(eve.addedYet(), /was not added/);
  await assert.rejects(eve.addedYet(), /Enter a code first/);
  assert.equal(eve.joined, false);
  assert.deepEqual((await laptop.ownDevices()).devices.map((d) => d.id), [1, 2]);

  // A newer code replaces one not used yet.
  const first = await laptop.showCode();
  await laptop.showCode();
  await assert.rejects(real.askToAdd(first.code), /expired or was already used/);
  await laptop.cancelCode();
  assert.deepEqual(await laptop.codeAnswered(), { state: 'over' });
});

test('a computer removes itself and deletes what it holds; the last one stays', async () => {
  await desktop.removeDevice(2);
  assert.match(desktop.snapshot().removed, /^This computer was removed from your Mohur account on \d+ \w+ \d{4}\. .*it deleted your conversations/);
  assert.equal(desktop.snapshot().held, 0);
  assert.equal(desktop.vault.data.held, undefined);
  assert.deepEqual(desktop.snapshot().convs, {});
  await assert.rejects(laptop.removeDevice(1), /This is your only device, so it stays/);
  await laptop.syncContacts();
  assert.deepEqual(devicesOf(laptop, AYLIN), [1]);
  await assert.rejects(laptop.removeDevice(2), /not on your account/);
  // What the desktop sent before it was removed still opens at Kamran's,
  // and does not bring it back.
  await heard(kamran, AYLIN, 2, false);
  await kamran.syncContacts();
  await kamran.pollOnce();
  assert.equal(texts(kamran, AYLIN).at(-1), 'in:and back');
  assert.deepEqual(devicesOf(kamran, AYLIN), [1]);
  await kamran.sendText(AYLIN, 'just the laptop');
  await laptop.pollOnce();
  assert.equal(texts(laptop, KAMRAN).at(-1), 'in:just the laptop');
  // With sessions with every device, and no other device of one's own, a
  // message takes no keys from anyone.
  const keysLeft = async (e) => (await e.api('GET', '/api/v1/prekeys')).count;
  const [mine, his] = [await keysLeft(laptop), await keysLeft(kamran)];
  await laptop.sendText(KAMRAN, 'no copies to make');
  await kamran.pollOnce();
  assert.equal(texts(kamran, AYLIN).at(-1), 'in:no copies to make');
  assert.deepEqual([await keysLeft(laptop), await keysLeft(kamran)], [mine, his]);
});

test('a computer whose answer was lost is added once, with the number both screens show (C161)', async () => {
  const before = (await laptop.ownDevices()).devices.map((d) => d.id);
  let pc = await engine('lossy');
  const { code } = await laptop.showCode();
  const request = pc.net.request.bind(pc.net);
  pc.net.request = async (method, url, opts) => {
    const res = await request(method, url, opts);
    if (url.endsWith('/devices/link/ask')) throw new Unreachable('socket hang up');
    return res;
  };
  const asked = await pc.askToAdd(code);
  const shown = await laptop.codeAnswered();
  assert.equal(shown.number, asked.number);
  await laptop.approveCode();
  // The list tells it from a computer in use until it comes back.
  const fresh = (await laptop.ownDevices()).devices.filter((d) => !before.includes(d.id));
  assert.deepEqual(fresh.map((d) => [d.label, d.app]), [['LOSSY', '']]);
  // It was switched off and on again since.
  pc = await engine('lossy');
  assert.equal(pc.snapshot().linking.number, asked.number);
  assert.equal((await pc.addedYet()).state, 'added');
  assert.equal(pc.me.device, fresh[0].id);
  await pc.syncContacts();
  const after = (await laptop.ownDevices()).devices.filter((d) => !before.includes(d.id));
  assert.deepEqual(after.map((d) => [d.id, d.label, d.app]), [[fresh[0].id, 'LOSSY', appVersion]]);
  await laptop.removeDevice(fresh[0].id);
});

// What the question before removing this computer promises (C3).
test('a computer that removed itself joins again with a new code, as a new device', async () => {
  const old = desktop.me;
  await desktop.joinAgain();
  // Nothing was left on it, and it promises nothing to bring back.
  assert.deepEqual(desktop.snapshot(), { joined: false, kept: { org: 'Alpha LLC', domain: 'alpha.devices.test', empty: true } });
  const { code } = await laptop.showCode();
  const asked = await desktop.askToAdd(code);
  assert.equal((await laptop.codeAnswered()).number, asked.number);
  await laptop.approveCode();
  assert.equal((await desktop.addedYet()).state, 'added');
  assert.equal(desktop.me.address, AYLIN);
  assert.ok(desktop.me.device > old.device);
  assert.equal(desktop.snapshot().removed, '');
  await desktop.syncContacts();
  await heard(kamran, AYLIN, desktop.me.device, true);
  await kamran.syncContacts();
  await kamran.sendText(AYLIN, 'back on both');
  await laptop.pollOnce();
  await desktop.pollOnce();
  assert.equal(texts(laptop, KAMRAN).at(-1), 'in:back on both');
  assert.deepEqual(texts(desktop, KAMRAN), ['in:back on both']);
});

// The server refuses a message that leaves out a device the sender's app has
// not heard of, so it goes again, to that one too (C30).
test('a computer added a moment ago misses nothing, before the apps that write to it hear of it', async () => {
  const late = await engine('late');
  const { code } = await laptop.showCode();
  await late.askToAdd(code);
  await laptop.codeAnswered();
  const { device } = await laptop.approveCode();
  // Before it is back, a colleague, a partner and another computer of one's
  // own write. The partner's server has read the list again by then.
  for (const e of [nigar, kamran, desktop]) assert.ok(!devicesOf(e, AYLIN).includes(device));
  await nigar.sendText(AYLIN, 'from a colleague');
  await heard(kamran, AYLIN, device, true);
  await kamran.sendText(AYLIN, 'from a partner');
  await desktop.sendText(KAMRAN, 'from my other computer');
  assert.equal((await late.addedYet()).state, 'added');
  await late.syncContacts();
  await late.pollOnce();
  assert.deepEqual(texts(late, NIGAR), ['in:from a colleague']);
  assert.deepEqual(texts(late, KAMRAN), ['in:from a partner', 'out:from my other computer']);
  for (const e of [nigar, kamran, desktop]) assert.ok(devicesOf(e, AYLIN).includes(device));
  await kamran.pollOnce();

  // Removed again, what it sent before says where it came from (S43).
  await late.sendText(KAMRAN, 'sent just before');
  await laptop.removeDevice(device);
  await heard(kamran, AYLIN, device, false);
  await kamran.syncContacts();
  await kamran.pollOnce();
  assert.deepEqual(convOf(kamran, AYLIN).slice(-2).map((m) => [m.text, m.gone]), [['from my other computer', undefined], ['sent just before', true]]);
});

// A lost computer may never update. It hears that it was removed all the
// same, and deletes what it holds (C42, C67).
test('an app too old for its server still hears that its computer was removed', async () => {
  const outdated = async (e) => {
    e.appVersion = '0.1.6';
    e.token = null;
    await assert.rejects(e.pollOnce(), (err) => err instanceof HttpError && err.status === 426);
    assert.match(e.snapshot().outdated, /too old for your organization's server/);
  };
  await outdated(desktop);
  assert.equal(desktop.snapshot().removed, '');
  assert.deepEqual(texts(desktop, KAMRAN), ['in:back on both', 'out:from my other computer']);
  await laptop.removeDevice(desktop.me.device);
  await assert.rejects(desktop.pollOnce(), (err) => err instanceof HttpError && err.status === 410);
  assert.match(desktop.snapshot().removed, /^This computer was removed from your Mohur account on /);
  assert.deepEqual(desktop.snapshot().convs, {});
  assert.equal(desktop.vault.data.me.auth, undefined);
  assert.equal(desktop.vault.data.me.identity, undefined);
  // Too old, it cannot join again either, and is asked to update first.
  await desktop.joinAgain();
  const { code } = await laptop.showCode();
  await assert.rejects(desktop.askToAdd(code), (err) => err instanceof HttpError && err.status === 426);
  // Someone still here is only asked to update, and keeps everything.
  const before = texts(nigar, AYLIN);
  await outdated(nigar);
  assert.equal(nigar.snapshot().removed, '');
  assert.deepEqual(texts(nigar, AYLIN), before);
});
