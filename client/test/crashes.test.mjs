// What becomes of a crash: the window's page is opened again when its
// process ends without the app, and the crash reports go (C107, C143). The
// real processes are ended by hand on the real app; here the window is
// played by the test.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { dropReports, Reopener, TIMES, WITHIN } from '../src/core/crashes.mjs';

const CRASH = { reason: 'crashed', exitCode: -1073741819 };

// played plays the window: did lists what the app did with it.
function played(over = {}) {
  const w = { now: 5000, there: true, joined: true, answer: true, did: [], logged: [] };
  w.r = new Reopener({
    alive: () => w.there,
    open: () => { w.did.push('open'); },
    ask: async () => { w.did.push('ask'); return w.answer; },
    quit: () => { w.did.push('quit'); },
    tell: () => w.joined,
    log: (m) => w.logged.push(m),
    clock: () => w.now,
    ...over,
  });
  return w;
}

test('a page whose process ended is opened again, whatever ended it, and the window says so until it is read', async () => {
  for (const reason of ['crashed', 'oom', 'killed', 'abnormal-exit', 'launch-failed', 'integrity-failure', 'memory-eviction', 'clean-exit']) {
    const w = played();
    assert.equal(w.r.reopened, false);
    await w.r.gone({ reason, exitCode: 7 });
    assert.deepEqual([w.did, w.r.reopened, w.logged], [['open'], true, [`the window's page ended: ${reason}, 7`]], reason);
    w.r.seen();
    assert.equal(w.r.reopened, false);
  }
  // Nobody has joined yet: there is no conversation to say it beside.
  const w = played();
  w.joined = false;
  await w.r.gone(CRASH);
  assert.deepEqual([w.did, w.r.reopened], [['open'], false]);
});

test('a page that keeps ending is opened three times in ten minutes, then the person is asked', async () => {
  const w = played();
  for (let i = 0; i < TIMES; i++) { await w.r.gone(CRASH); w.now += 1000; }
  assert.deepEqual(w.did, ['open', 'open', 'open']);
  await w.r.gone(CRASH);
  assert.deepEqual(w.did.slice(3), ['ask', 'open']);
  // Yes begins the count again.
  w.did.length = 0;
  for (let i = 0; i < TIMES; i++) await w.r.gone(CRASH);
  assert.deepEqual(w.did, ['open', 'open', 'open']);
  // No quits, and opens nothing.
  w.did.length = 0;
  w.answer = false;
  w.r.seen();
  await w.r.gone(CRASH);
  assert.deepEqual([w.did, w.r.reopened], [['ask', 'quit'], false]);
});

test('a page that ends now and then is never asked about', async () => {
  const w = played();
  for (let i = 0; i < 20; i++) {
    await w.r.gone(CRASH);
    w.now += WITHIN / TIMES;
  }
  assert.deepEqual(new Set(w.did), new Set(['open']));
  // One a moment sooner than that is.
  const s = played();
  for (let i = 0; i <= TIMES; i++) {
    await s.r.gone(CRASH);
    s.now += WITHIN / TIMES - 1;
  }
  assert.deepEqual(s.did, ['open', 'open', 'open', 'ask', 'open']);
});

test('a closed window is not opened again, nor one closed while the person is asked, and they are asked once', async () => {
  const w = played();
  w.there = false;
  await w.r.gone(CRASH);
  assert.deepEqual([w.did, w.logged], [[], []]);

  for (const answer of [true, false]) {
    let say;
    const c = played({ ask: () => { c.did.push('ask'); return new Promise((r) => { say = r; }); } });
    for (let i = 0; i < TIMES; i++) await c.r.gone(CRASH);
    c.did.length = 0;
    const asking = c.r.gone(CRASH);
    await c.r.gone(CRASH);
    assert.deepEqual(c.did, ['ask']);
    c.there = false;
    say(answer);
    await asking;
    assert.deepEqual(c.did, ['ask']);
  }

  // A question that could not be asked is asked at the next end.
  let fails = true;
  const f = played({ ask: async () => { f.did.push('ask'); if (fails) throw new Error('no dialog'); return true; } });
  for (let i = 0; i < TIMES; i++) await f.r.gone(CRASH);
  f.did.length = 0;
  await assert.rejects(f.r.gone(CRASH), /no dialog/);
  fails = false;
  await f.r.gone(CRASH);
  assert.deepEqual(f.did, ['ask', 'ask', 'open']);
});

test('the crash reports go at once, and nothing else of the crash reporter\'s', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-crashes-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  // Nothing crashed yet, and no folder.
  await dropReports(path.join(dir, 'none'));
  fs.mkdirSync(path.join(dir, 'reports'));
  for (const f of ['reports/a.dmp', 'reports/b.dmp', 'reports/a.txt', 'metadata', 'settings.dat', 'other.dmp']) fs.writeFileSync(path.join(dir, f), 'x');
  await dropReports(dir);
  assert.deepEqual(fs.readdirSync(dir, { recursive: true }).map((f) => String(f).replaceAll('\\', '/')).sort(), ['metadata', 'other.dmp', 'reports', 'reports/a.txt', 'settings.dat']);
});
