// A computer's clock that is wrong, or jumps. It deletes nothing before its
// time, hides no new message as read and keeps nothing waiting (C103, C69,
// C28), and a sender's clock dates a message no later than it came (C35).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { Unreachable } from '../src/core/net.mjs';
import { DAY, heard, passed, whole } from '../src/core/time.mjs';
import { aylin, nigar, MIN, world } from '../testing/world.mjs';

const HOUR = 60 * MIN;
const NOW = Date.UTC(2026, 11, 20, 9);
const FIRST = Date.UTC(2026, 0, 1);
const YEAR = 365 * DAY;

// ── The time the server gave, carried on ──

// after is the state after each of these stretches, one step each.
const after = (t, ...steps) => steps.reduce((s, ms) => passed(s, s.clock + ms), t);

test('time the app sees pass counts as it passes', () => {
  let t = heard(NOW, NOW - YEAR);
  for (const step of [0, 1, MIN, HOUR, DAY - 1, DAY]) {
    const next = passed(t, t.clock + step);
    assert.deepEqual(next, { at: t.at + step, clock: t.clock + step, gaps: [] });
    t = next;
  }
});

test('a longer stretch counts one day at once, and the rest after thirty days seen', () => {
  let t = after(heard(NOW, NOW), YEAR);
  assert.equal(t.at, NOW + DAY);
  t = after(t, ...Array(29).fill(DAY), DAY - 1);
  assert.equal(t.at, NOW + 31 * DAY - 1);
  t = after(t, 1);
  assert.deepEqual(t, { at: NOW + YEAR + 30 * DAY, clock: NOW + YEAR + 30 * DAY, gaps: [] });
  // The line itself: a day and a moment leaves that moment to wait.
  assert.deepEqual(after(heard(NOW, NOW), DAY + 1).gaps, [{ ms: 1, wait: 30 * DAY }]);
});

test('the time with every stretch in full goes on as the clock does, and back with it', () => {
  for (const off of [0, YEAR, -3 * HOUR]) {
    const t = after(heard(NOW, NOW + off), HOUR, 10 * DAY, DAY, 40 * DAY, MIN);
    assert.ok(t.at < NOW + 5 * DAY);
    assert.equal(whole(t), NOW + 51 * DAY + HOUR + MIN);
    assert.equal(whole(after(t, -20 * DAY)), NOW + 31 * DAY + HOUR + MIN);
  }
  assert.equal(whole(heard(NOW, NOW + YEAR)), NOW);
});

test('an app closed at weekends is never ahead, and no more than six weekends behind', () => {
  let t = heard(NOW, NOW);
  let most = 0;
  for (let week = 0; week < 60; week++) {
    for (const step of [...Array(4).fill([8 * HOUR, 16 * HOUR]).flat(), 8 * HOUR, 64 * HOUR]) {
      t = after(t, step);
      assert.ok(t.at <= t.clock);
      most = Math.max(most, t.clock - t.at);
      assert.ok(t.gaps.length <= 8);
    }
  }
  assert.equal(most, 6 * 40 * HOUR);
});

test('a clock put back takes back what it had jumped over, and time never goes back with it', () => {
  let t = after(heard(NOW, NOW), YEAR, -YEAR);
  assert.deepEqual(t, { at: NOW + DAY, clock: NOW, gaps: [{ ms: 0, wait: 0 }].slice(1) });
  // Of two stretches the later one goes first, and the rest of the other stays.
  t = after(heard(NOW, NOW), 3 * DAY, 4 * DAY, -4 * DAY);
  assert.deepEqual(t.gaps, [{ ms: DAY, wait: 29 * DAY }]);
  // Put back without a jump before it, nothing passes and nothing is owed.
  assert.deepEqual(after(heard(NOW, NOW), -YEAR), { at: NOW, clock: NOW - YEAR, gaps: [] });
  assert.equal(after(heard(NOW, NOW), -YEAR, DAY).at, NOW + DAY);
});

// ── Deleting by age ──

const message = (id, age, extra = {}) => ({ id, dir: 'in', kind: 'text', text: id, at: NOW - age, received: NOW - age, ...extra });
const FILE = 'F'.repeat(22);
const COPY = 'C'.repeat(22);

// app is an app with messages of some ages and the copy of a file it sent,
// whose organization keeps messages 7 days. Its server answers with the time
// net.date gives, or not at all.
function app(t, { data = {}, clock = NOW, retention = 7 } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-clock-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  fs.mkdirSync(path.join(dir, 'sent'));
  for (const id of [FILE, COPY]) fs.writeFileSync(path.join(dir, 'sent', id), 'sealed');
  const a = { clock, ticks: undefined, date: undefined, saves: 0, dir };
  const vault = {
    file: path.join(dir, 'vault.bin'), save: async () => { a.saves++; },
    data: {
      v: 1, retention, orgs: {}, pins: {}, people: [], notices: [], outbox: [],
      signal: { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 },
      me: { address: aylin, name: 'Aylin', domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: 'o', orgName: 'Alpha LLC', device: 1 },
      time: heard(NOW, NOW),
      convs: { [nigar]: [message('old', 6 * DAY), { id: FILE, dir: 'out', kind: 'file', file: { name: 'a.pdf', local: true }, at: NOW - 5 * DAY, received: NOW - 5 * DAY, status: 'sent' }, message('new', HOUR)] },
      ...data,
    },
  };
  const net = {
    txt: async () => { throw new Error('offline'); },
    request: async (method, url, opts) => {
      if (a.date === undefined) throw new Unreachable('offline');
      opts.dated(a.date);
      return { orgs: [], people: [], directory: 1, retention };
    },
  };
  // Started again, it knows no more than its vault does.
  a.start = () => {
    a.e = new Engine(vault, net, { appVersion: '0.2.0', clock: () => a.clock, ticks: () => a.ticks ?? performance.now() });
    a.e.token = 't';
  };
  a.start();
  a.ids = () => (a.e.vault.data.convs[nigar] || []).map((m) => m.id);
  a.copies = () => fs.readdirSync(path.join(dir, 'sent'));
  // open is the app opened for a moment: it tidies as it starts. Its loop
  // does not run here, so only sync hears the server.
  a.open = async () => {
    const { removed } = a.e.vault.data;
    a.e.vault.data.removed = { text: 'x', at: NOW };
    await a.e.start();
    await a.e.stop();
    if (removed) a.e.vault.data.removed = removed; else delete a.e.vault.data.removed;
  };
  a.sync = async (date) => {
    a.date = date;
    await a.e.syncContacts();
    a.date = undefined;
  };
  return a;
}
const all = ['old', FILE, 'new'];

test('a clock that jumps ahead while the server cannot be reached deletes nothing, and once right nothing was lost', async (t) => {
  for (const jump of [3 * DAY, 8 * DAY, 31 * DAY, YEAR, 100 * YEAR]) {
    const a = app(t);
    a.clock += jump;
    await a.open();
    assert.deepEqual(a.ids(), all, `after ${jump / DAY} days`);
    assert.deepEqual(a.copies(), [FILE], 'a copy no message names goes, and only that');
    a.clock = NOW + HOUR;
    await a.open();
    assert.deepEqual(a.ids(), all);
  }
});

test('no limit, and the clock a year ahead: the copies of sent files stay', async (t) => {
  const a = app(t, { retention: 0 });
  a.clock += YEAR;
  await a.open();
  assert.deepEqual(a.copies(), [FILE]);
  assert.equal(a.e.snapshot().convs[nigar][1].file.saveable, true);
  // Thirty days by both clocks, and the copy goes.
  await a.sync(NOW + 25 * DAY + 1);
  await a.open();
  assert.deepEqual(a.copies(), []);
  assert.equal(a.e.snapshot().convs[nigar][1].file.saveable, false);
});

test('one clock that says it is time deletes nothing, whichever it is; both do', async (t) => {
  const late = NOW + 8 * DAY;
  const here = app(t, { clock: late });
  await here.sync(NOW);
  assert.deepEqual(here.ids(), all, 'this computer\'s clock alone');
  const there = app(t);
  await there.sync(late);
  await there.open();
  assert.deepEqual(there.ids(), all, 'the server\'s clock alone');
  assert.deepEqual(there.copies(), [FILE]);
  const both = app(t, { clock: late });
  await both.sync(late);
  assert.deepEqual(both.ids(), []);
  assert.deepEqual(both.copies(), []);
  // To the moment: a message goes once it is older than 7 days.
  const line = app(t, { clock: NOW + YEAR });
  await line.sync(NOW + DAY);
  assert.deepEqual(line.ids(), all);
  await line.sync(NOW + DAY + 1);
  assert.deepEqual(line.ids(), [FILE, 'new']);
});

test('an app that hears no server still deletes in time, by the days it sees, and after a long stretch some days later', async (t) => {
  const a = app(t);
  a.clock = NOW + DAY;
  await a.open();
  assert.deepEqual(a.ids(), all);
  a.clock += HOUR;
  await a.open();
  assert.deepEqual(a.ids(), [FILE, 'new']);

  // Closed for 30 days, then opened every day.
  const b = app(t);
  b.clock = NOW + 30 * DAY;
  await b.open();
  assert.deepEqual(b.ids(), all);
  b.e.vault.data.convs[nigar].push(message('later', -30 * DAY));
  const each = [];
  for (let n = 1; n <= 30; n++) {
    b.clock += DAY;
    await b.open();
    each.push(b.ids().join(' '));
  }
  // What was there goes as the days add up to its seven, and what came after
  // the stretch once the stretch counts in full.
  assert.deepEqual(each, [`${FILE} new later`, ...Array(4).fill('new later'), ...Array(24).fill('later'), '']);
  // The time carried on is kept, or each start would count from the same day.
  assert.ok(b.saves >= 30);
});

// C69: the wrong clock and the server that cannot be reached go together, as
// no certificate is good a year from now.
test('a clock a year ahead that is set right within thirty days of use loses nothing', async (t) => {
  const a = app(t, { retention: 90 });
  a.clock += YEAR;
  for (let n = 0; n < 29; n++) {
    await a.open();
    assert.deepEqual(a.ids(), all, `day ${n}`);
    a.clock += DAY;
  }
  a.clock -= YEAR;
  await a.open();
  assert.deepEqual(a.ids(), all);
  assert.deepEqual(a.copies(), [], 'a copy of a file goes after its thirty days');
});

test('a right clock is not called wrong after days closed, or asleep, with no server to ask', async (t) => {
  const off = (a) => a.e.snapshot({}).clockOff;
  for (const closed of [true, false]) {
    for (const ahead of [0, 3 * HOUR, -3 * HOUR]) {
      const a = app(t);
      a.ticks = 0;
      a.clock = NOW + ahead;
      await a.sync(NOW);
      assert.equal(off(a), ahead);
      for (const days of [10, 1, 40]) {
        a.clock += days * DAY;
        a.ticks += days * DAY;
        if (closed) a.start();
        await a.open();
        assert.equal(off(a), ahead, `${closed ? 'closed' : 'asleep'} for ${days} days, ${ahead / HOUR} hours ahead`);
      }
      // The next answer decides.
      await a.sync(a.clock - HOUR);
      assert.equal(off(a), HOUR);
    }
  }
});

test('a clock that jumps while the app runs is still called wrong, until it is set right', async (t) => {
  const a = app(t);
  a.ticks = 0;
  await a.sync(NOW);
  a.clock += 10 * DAY;
  await a.open();
  assert.equal(a.e.snapshot({}).clockOff, 9 * DAY);
  a.clock -= 10 * DAY;
  await a.sync(NOW);
  assert.equal(a.e.snapshot({}).clockOff, 0);
});

test('time carried on is saved once an hour, not at every look', async (t) => {
  const a = app(t, { data: { convs: {} } });
  for (let n = 0; n < 59; n++) { a.clock += MIN; await a.open(); }
  assert.equal(a.saves, 0);
  a.clock += MIN;
  await a.open();
  assert.equal(a.saves, 1);
  assert.deepEqual(a.e.vault.data.time, { at: NOW + HOUR, clock: NOW + HOUR, gaps: [] });
});

test('an app from before the server\'s time was kept starts from the newest it knows', async (t) => {
  const made = (clock, data = {}) => app(t, { clock, data: { time: undefined, ...data } });
  const far = made(NOW + YEAR);
  await far.open();
  assert.deepEqual(far.ids(), all);
  assert.equal(far.e.vault.data.time.at, NOW - HOUR + DAY);
  // A clock behind as it is updated does not date what it holds anew.
  const behind = made(NOW - YEAR);
  await behind.open();
  assert.equal(behind.e.vault.data.convs[nigar][2].received, NOW - HOUR);
  // Held and set-aside conversations count too, and with none at all it is now.
  const { convs } = app(t).e.vault.data;
  assert.equal(made(NOW + YEAR, { convs: {}, kept: { held: { convs, until: 0 } } }).e.vault.data.time.at, NOW - HOUR);
  assert.equal(made(NOW, { convs: {} }).e.vault.data.time.at, NOW);
  // A sender's time is not one it knows.
  assert.equal(made(NOW + YEAR, { convs: { [nigar]: [message('x', DAY, { at: 9e15 })] } }).e.vault.data.time.at, NOW - DAY);
});

test('a message is kept by the later clock, so one behind deletes nothing once it is right', async (t) => {
  const s = world(NOW);
  s.date = NOW;
  s.retention = 7;
  // Aylin's computer is 40 days behind.
  s.A.now = NOW - 40 * DAY;
  await s.A.e.syncContacts();
  await s.N1.e.syncContacts();
  await s.A.e.sendText(nigar, 'Written.');
  await s.N1.e.sendText(aylin, 'Received.');
  await s.A.e.pollOnce();
  s.A.e.vault.data.outbox.push({ to: nigar, payload: { v: 1, kind: 'text', id: s.A.e.vault.data.convs[nigar][0].id, text: 'Written.', at: s.A.now } });
  const had = s.A.e.vault.data.convs[nigar].map((m) => [m.dir, m.received]);
  assert.deepEqual(had, [['out', NOW], ['in', NOW]]);
  s.A.now = NOW;
  await s.A.e.syncContacts();
  assert.deepEqual(s.A.texts(nigar), ['out: Written.', 'in: Received.']);
  assert.equal(s.A.e.vault.data.outbox.length, 1, 'what still waits goes with its message');
  s.now = s.A.now = s.date = NOW + 7 * DAY + 1;
  await s.A.e.syncContacts();
  assert.deepEqual([s.A.texts(nigar), s.A.e.vault.data.outbox], [[], []]);
});

test('what a clock ahead wrote is dated back once it is right, so it stays no longer than the rest', async (t) => {
  const a = app(t, { clock: NOW + YEAR });
  const d = a.e.vault.data;
  d.convs[nigar].push(message('ahead', -YEAR), message('odd', 0, { at: 9e15 }), message('words', 0, { at: 'soon' }), message('never', 0, { at: undefined }));
  d.pins[nigar] = { name: 'Nigar', devices: {}, gone: { 2: { identityKey: 'k', at: NOW + YEAR }, 3: { identityKey: 'k', at: NOW - DAY } }, missing: NOW + YEAR };
  d.signal.retired = [{ id: 1, at: NOW + YEAR }, { id: 2, at: NOW - DAY }];
  d.signal.preKeyAt = { 5: { made: 0, gone: NOW + YEAR }, 6: { made: 0 } };
  const stamps = () => d.convs[nigar].slice(3).map((m) => [m.at, m.received]);
  // While this computer's clock is the later one, that day may have come.
  await a.open();
  assert.deepEqual(stamps(), [[NOW + YEAR, NOW + YEAR], [NOW, NOW], [NOW, NOW], [NOW, NOW]]);
  a.clock = NOW;
  const saves = a.saves;
  await a.open();
  assert.ok(a.saves > saves);
  const right = a.e.vault.data.time.at;
  assert.equal(right, NOW + DAY, 'the day the jump counted');
  assert.deepEqual(stamps()[0], [right, right]);
  assert.deepEqual([d.pins[nigar].gone[2].at, d.pins[nigar].gone[3].at, d.pins[nigar].missing], [right, NOW - DAY, right]);
  assert.deepEqual(d.signal.retired.map((r) => r.at), [right, NOW - DAY]);
  assert.deepEqual(d.signal.preKeyAt, { 5: { made: 0, gone: right }, 6: { made: 0 } });
  await a.sync(NOW);
  assert.deepEqual(stamps()[0], [NOW, NOW]);
});

// F16: what waits for its sender to be checked went by the later clock, so
// one that jumped ahead dropped it an hour after it came.
test('a message that waits to be checked is dropped once both clocks say its 30 days are over, not one', async () => {
  const kamran = 'kamran@beta.example';
  const s = world(NOW);
  s.date = NOW;
  // Beta is held, as its DNS record does not give its new key.
  const base = s.A.e.net.request;
  s.A.e.net.request = async (method, url, opts) => {
    const r = await base(method, url, opts);
    return new URL(url).pathname === '/api/v1/contacts' ? { ...r, orgs: [...r.orgs, { domain: 'beta.example', name: 'Beta LLC', key: 'new' }] } : r;
  };
  s.A.e.net.txt = async () => { throw new Error('no answer'); };
  const d = s.A.e.vault.data;
  d.orgs['beta.example'] = { name: 'Beta LLC', key: 'old', blocked: false };
  d.pins[kamran] = { name: 'Kamran', devices: { 1: { identityKey: 'k', issued: 1 } }, gone: {} };
  await s.A.e.syncContacts();
  assert.equal(d.orgs['beta.example'].blocked, true);
  const come = () => s.box[`${aylin}.1`].push({ id: crypto.randomUUID(), from: kamran, fromDevice: 1, fromCert: null, type: 2, body: 'AA' });
  come();
  await s.A.e.pollOnce();
  assert.equal(d.waiting.length, 1);

  // The computer's clock 31 days ahead, and then the server's.
  s.A.now = NOW + 31 * DAY;
  await s.A.e.syncContacts();
  assert.deepEqual([d.waiting.length, s.A.texts(kamran)], [1, []]);
  // One that comes meanwhile is dated by the clock that is ahead, and is
  // taken back once that is right.
  come();
  await s.A.e.pollOnce();
  assert.equal(d.waiting[1].received, NOW + 31 * DAY);
  s.A.now = NOW;
  await s.A.e.syncContacts();
  assert.deepEqual(d.waiting.map((w) => w.received), [NOW, NOW]);
  s.date = NOW + 31 * DAY;
  await s.A.e.syncContacts();
  assert.deepEqual([d.waiting.length, s.A.texts(kamran)], [2, []]);

  // Both: the days are over, and one line says so.
  s.now = s.A.now = s.date = NOW + 30 * DAY;
  await s.A.e.syncContacts();
  assert.equal(d.waiting.length, 2);
  s.now = s.A.now = s.date = NOW + 30 * DAY + 1;
  await s.A.e.syncContacts();
  assert.equal(d.waiting, undefined);
  assert.deepEqual(d.convs[kamran].map((m) => m.text), ['2 messages waited 30 days for their sender to be checked, and were dropped.']);
});

test('conversations held after a removal go once either clock says their days are over', async (t) => {
  const held = () => ({ removed: { text: 'x', at: NOW }, convs: {}, held: { until: NOW + 7 * DAY, convs: { [nigar]: [message('hidden', DAY)] } } });
  const here = app(t, { data: held(), retention: 0 });
  here.clock = NOW + 7 * DAY - 1;
  await here.open();
  assert.ok(here.e.vault.data.held);
  here.clock += 1;
  await here.open();
  assert.equal(here.e.vault.data.held, undefined);
  // Put back, this computer's clock holds nothing longer.
  const back = app(t, { data: held(), retention: 0 });
  back.clock = NOW - YEAR;
  for (let n = 0; n < 7; n++) {
    await back.open();
    assert.ok(back.e.vault.data.held, `day ${n}`);
    back.clock += DAY;
  }
  await back.open();
  assert.equal(back.e.vault.data.held, undefined);
});

test('the time carried on goes along when an app is set aside to join again, and comes back', async (t) => {
  const a = app(t, { data: { removed: { text: 'x', at: NOW } } });
  a.clock += 20 * DAY;
  await a.e.joinAgain();
  await a.e.start();
  await a.e.stop();
  assert.equal(a.e.vault.data.time.at, NOW + DAY);
  assert.equal(a.e.vault.data.kept.convs[nigar].length, 3);
  await a.e.backToKept();
  assert.equal(a.e.vault.data.time.at, NOW + DAY);
  assert.deepEqual(a.ids(), all);
});

// ── Read and unread ──

test('a message that comes after the clock went back is unread, and its sender hears when it is read', async () => {
  const s = world();
  s.A.now = s.now + HOUR;
  await s.A.e.syncContacts();
  await s.N1.e.syncContacts();
  const unread = () => s.A.e.snapshot().people.find((p) => p.address === nigar).unread;
  const read = () => s.N1.conv(aylin).filter((m) => m.status === 'read').length;
  await s.N1.e.sendText(aylin, 'One.');
  await s.A.e.pollOnce();
  assert.equal(unread(), 1);
  assert.equal(await s.A.e.markRead(nigar), true);
  assert.equal(unread(), 0);
  await s.N1.e.pollOnce();
  assert.equal(read(), 1);

  s.A.now = s.now - DAY;
  await s.N1.e.sendText(aylin, 'Two.');
  await s.A.e.pollOnce();
  assert.equal(unread(), 1);
  assert.equal(await s.A.e.markRead(nigar), true);
  assert.deepEqual([unread(), await s.A.e.markRead(nigar)], [0, false]);
  await s.N1.e.pollOnce();
  assert.equal(read(), 2);
});

test('what one computer read counts as read on the other, whatever their clocks say', async () => {
  const s = world();
  s.N2.now = s.now - 2 * DAY;
  for (const w of [s.A, s.N1, s.N2]) await w.e.syncContacts();
  const unread = (w) => w.e.snapshot().people.find((p) => p.address === aylin).unread;
  await s.A.e.sendText(nigar, 'One.');
  await s.A.e.sendText(nigar, 'Two.');
  await s.N1.e.pollOnce();
  // Three is on the second computer before the first one, which has only two,
  // says what was read there; Four comes after that, with its clock put back.
  await s.A.e.sendText(nigar, 'Three.');
  await s.N2.e.pollOnce();
  assert.deepEqual([unread(s.N1), unread(s.N2)], [2, 3]);
  await s.N1.e.markRead(aylin);
  await s.N2.e.pollOnce();
  assert.deepEqual([unread(s.N1), unread(s.N2)], [0, 1]);
  s.N2.now -= DAY;
  await s.A.e.sendText(nigar, 'Four.');
  await s.N2.e.pollOnce();
  assert.equal(unread(s.N2), 2);
});

test('what an app up to 0.2.0 counted as read stays read, also in what it set aside', () => {
  const convs = () => ({ [nigar]: [message('a', 3 * DAY), { id: 'b', dir: 'out', kind: 'text', text: 'b', at: NOW - 2 * DAY, status: 'sent' }, message('c', DAY)], [aylin]: [message('d', 3 * DAY), message('e', DAY)] });
  const part = () => ({ convs: convs(), pins: {}, read: { [nigar]: NOW - DAY }, readFrom: NOW - 2 * DAY });
  const data = { ...part(), me: null, held: part(), kept: { ...part(), held: part() } };
  new Engine({ data, save: async () => {} }, null);
  for (const d of [data, data.held, data.kept, data.kept.held]) {
    assert.deepEqual(Object.values(d.convs).flat().map((m) => [m.id, m.seen]), [['a', true], ['b', undefined], ['c', true], ['d', true], ['e', undefined]]);
    assert.ok(!('read' in d) && !('readFrom' in d));
  }
});

// ── What a sender says about the time ──

test('a message is dated by its sender only between the first Mohur and when it came', async () => {
  const s = world(NOW);
  await s.A.e.syncContacts();
  await s.N1.e.syncContacts();
  await s.N2.e.syncContacts();
  const cases = [[NOW - DAY, NOW - DAY], [NOW, NOW], [NOW + 1, NOW], [9e15, NOW], [1e308, NOW], [-1, FIRST], [0, FIRST], [FIRST - 1, FIRST], [FIRST, FIRST],
    [null, NOW], [undefined, NOW], ['9', NOW], [{}, NOW], [[], NOW], [true, NOW]];
  for (const [i, [at]] of cases.entries()) {
    const id = String(i).padStart(22, 'M');
    s.N1.e.vault.data.outbox.push({ to: aylin, payload: { v: 1, kind: 'text', id, text: String(i), at } },
      // Another of one's own computers is believed no further.
      { to: nigar, payload: { v: 1, kind: 'text', id, text: String(i), at, to: aylin } });
  }
  await s.N1.e.flushOutbox();
  await s.A.e.pollOnce();
  await s.N2.e.pollOnce();
  for (const conv of [s.A.e.vault.data.convs[nigar], s.N2.e.vault.data.convs[aylin]]) {
    assert.deepEqual(conv.map((m) => m.at), cases.map(([, at]) => at));
    assert.ok(conv.every((m) => m.received === NOW));
  }
  assert.ok(s.A.e.snapshot().people.every((p) => p.lastAt <= NOW));
});

// ── Waiting ──

test('a clock put back keeps no message waiting, and no contacts unread', async () => {
  const s = world();
  const e = s.A.e;
  await e.syncContacts();
  s.A.refuse = () => { throw new Unreachable('offline'); };
  await e.sendText(nigar, 'Waits.');
  await e.flushOutbox();
  s.A.refuse = () => {};
  const tries = s.A.sends.length;
  s.A.now = s.now - 2 * HOUR;
  const { reads } = s.A;
  assert.equal(await e.refreshIfStale(), false);
  s.now += 4999;
  await e.flushOutbox();
  assert.equal(s.A.sends.length, tries, 'tried before its wait was over');
  s.now += 1;
  await e.flushOutbox();
  assert.equal(s.A.conv(nigar).at(-1).status, 'sent');
  s.now += 10000;
  assert.equal(await e.refreshIfStale(), true);
  assert.equal(s.A.reads, reads + 1);
});

test('the loop reads the contacts every minute while the clock goes back', async () => {
  const s = world();
  const e = s.A.e;
  e.refreshKeys = async () => {};
  const { request } = e.net;
  let polls = 0;
  e.net.request = async (method, url, opts) => {
    // Each long poll ends after 30 seconds, and the clock loses an hour.
    if (url.endsWith('/api/v1/inbox?wait=1')) {
      s.now += 30000;
      s.A.now = (s.A.now ?? s.now) - HOUR;
      if (++polls === 8) e.running = false;
      await new Promise((r) => setTimeout(r, 1));
    }
    return request(method, url, opts);
  };
  await e.start();
  await e.loop;
  await e.stop();
  assert.equal(s.A.reads, 4);
});

test('keys dated ahead are replaced at once, not when that day comes', async () => {
  const s = world();
  const e = s.A.e;
  const posts = [];
  e.api = async (method, p, opts) => {
    if (method === 'GET') return { ids: Array.from({ length: 50 }, (_, i) => i + 1), count: 50, signed: 1, kyber: 1 };
    posts.push(opts.body);
    return {};
  };
  for (let i = 1; i <= 50; i++) e.vault.data.signal.prekeys[i] = 'k';
  const made = s.now;
  for (const [ahead, replaced] of [[0, 0], [7 * DAY - 1, 0], [7 * DAY, 1], [YEAR, 1]]) {
    Object.assign(e.vault.data.signal, { current: 1, next: undefined, retired: [] });
    posts.length = 0;
    s.now = made - ahead;
    await e.refreshKeys();
    assert.equal(posts.filter((p) => p.signedPreKey).length, replaced, `made ${ahead / DAY} days ahead`);
  }
});
