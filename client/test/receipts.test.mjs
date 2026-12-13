// Delivery and read receipts, without servers: what a receipt may change,
// the times it may set, and to whom an app says it read something.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Engine } from '../src/core/engine.mjs';
import { applyReceipt, batches, MAX_IDS } from '../src/core/receipts.mjs';

const min = 60000;
const now = Date.UTC(2026, 11, 5, 12, 0, 0);
const out = (id, extra = {}) => ({ id, dir: 'out', kind: 'text', text: id, at: now - 10 * min, status: 'sent', ...extra });

test('a receipt marks one\'s own message delivered, then read, with times', () => {
  const conv = [out('a'), out('b')];
  assert.equal(applyReceipt(conv, 'delivered', ['a'], now - 9 * min, now), true);
  assert.deepEqual([conv[0].status, conv[0].deliveredAt, conv[0].readAt], ['delivered', now - 9 * min, undefined]);
  assert.equal(conv[1].status, 'sent', 'a message not named changed');
  assert.equal(applyReceipt(conv, 'read', ['a'], now - 2 * min, now), true);
  assert.deepEqual([conv[0].status, conv[0].deliveredAt, conv[0].readAt], ['read', now - 9 * min, now - 2 * min]);

  // Read with no delivery receipt before it: delivered at the same moment.
  assert.equal(applyReceipt(conv, 'read', ['b'], now - 5 * min, now), true);
  assert.deepEqual([conv[1].status, conv[1].deliveredAt, conv[1].readAt], ['read', now - 5 * min, now - 5 * min]);

  // A message delivered before times were kept gets a read time only.
  const old = [out('c', { status: 'delivered' })];
  applyReceipt(old, 'read', ['c'], now - min, now);
  assert.deepEqual([old[0].status, old[0].deliveredAt, old[0].readAt], ['read', undefined, now - min]);
});

test('a time is believed only between sending and the receipt\'s arrival', () => {
  const cases = [
    [now + 365 * 24 * 60 * min, now], [now + 1, now], [now - 3 * min, now - 3 * min], [now - 10 * min, now - 10 * min],
    [now - 11 * min, now - 10 * min], [0, now - 10 * min], [-1e15, now - 10 * min],
    [undefined, now], [null, now], ['12:00', now], [String(now - min), now], [NaN, now], [Infinity, now], [-Infinity, now], [{ valueOf: () => now - min }, now], [[now - min], now],
  ];
  for (const [given, want] of cases) {
    const conv = [out('a')];
    applyReceipt(conv, 'delivered', ['a'], given, now);
    assert.equal(conv[0].deliveredAt, want, `delivered at ${String(given)}`);
    const read = [out('a')];
    applyReceipt(read, 'read', ['a'], given, now);
    assert.equal(read[0].readAt, want, `read at ${String(given)}`);
  }
  // Read is never before delivered.
  const conv = [out('a')];
  applyReceipt(conv, 'delivered', ['a'], now - 4 * min, now);
  applyReceipt(conv, 'read', ['a'], now - 8 * min, now);
  assert.equal(conv[0].readAt, now - 4 * min);
  // A message dated after this computer's clock (the clock was set back)
  // takes the receipt's arrival as its time.
  const ahead = [out('a', { at: now + 60 * min })];
  applyReceipt(ahead, 'read', ['a'], now + 30 * min, now);
  assert.deepEqual([ahead[0].deliveredAt, ahead[0].readAt], [now, now]);
});

test('the first time stays, and no receipt moves a message back', () => {
  const conv = [out('a')];
  applyReceipt(conv, 'delivered', ['a'], now - 9 * min, now);
  assert.equal(applyReceipt(conv, 'delivered', ['a'], now - 5 * min, now), false);
  assert.equal(conv[0].deliveredAt, now - 9 * min);
  applyReceipt(conv, 'read', ['a'], now - 4 * min, now);
  assert.equal(applyReceipt(conv, 'read', ['a'], now - 3 * min, now), false);
  assert.equal(applyReceipt(conv, 'delivered', ['a'], now - 2 * min, now), false);
  assert.deepEqual([conv[0].status, conv[0].deliveredAt, conv[0].readAt], ['read', now - 9 * min, now - 4 * min]);
});

test('a message shown as not sent that arrived after all takes its receipts', () => {
  // The answer to its sending was lost, so the app showed it as not sent;
  // the recipient's receipts show it arrived.
  const conv = [out('lost', { status: 'failed' }), out('read', { status: 'failed' })];
  assert.equal(applyReceipt(conv, 'delivered', ['lost'], now - 5 * min, now), true);
  assert.deepEqual([conv[0].status, conv[0].deliveredAt], ['delivered', now - 5 * min]);
  assert.equal(applyReceipt(conv, 'read', ['read'], now - 4 * min, now), true);
  assert.deepEqual([conv[1].status, conv[1].deliveredAt, conv[1].readAt], ['read', now - 4 * min, now - 4 * min]);
});

test('a receipt changes only one\'s own sent messages that it names', () => {
  const conv = [
    out('odd', { status: 'whatever' }),
    out('none', { status: undefined }),
    { id: 'theirs', dir: 'in', kind: 'text', text: 'x', at: now - min, status: 'sent' },
    { id: 'note', dir: 'system', kind: 'notice', text: 'x', at: now - min },
    out('__proto__'),
  ];
  const before = JSON.stringify(conv);
  for (const kind of ['delivered', 'read']) {
    assert.equal(applyReceipt(conv, kind, ['odd', 'none', 'theirs', 'note'], now - min, now), false, kind);
  }
  assert.equal(JSON.stringify(conv), before);
  // Malformed receipts change nothing.
  const fine = [out('a')];
  const odd = [
    [fine, 'seen', ['a']], [fine, 'receipt', ['a']], [fine, '', ['a']], [fine, undefined, ['a']],
    [fine, 'read', 'a'], [fine, 'read', { 0: 'a', length: 1 }], [fine, 'read', null], [fine, 'read', undefined], [fine, 'read', [['a']]], [fine, 'read', [{ toString: () => 'a' }]],
    [undefined, 'read', ['a']], [null, 'read', ['a']], [{}, 'read', ['a']], [Object.prototype, 'read', ['a']], ['a', 'read', ['a']],
  ];
  for (const [c, kind, ids] of odd) assert.equal(applyReceipt(c, kind, ids, now - min, now), false, `${String(kind)} ${JSON.stringify(ids)}`);
  assert.equal(fine[0].status, 'sent');
  // Only the first MAX_IDS ids count.
  const junk = Array.from({ length: MAX_IDS }, (_, i) => 'x' + i);
  assert.equal(applyReceipt(fine, 'read', [...junk, 'a'], now - min, now), false);
  assert.equal(applyReceipt(fine, 'read', ['a', ...junk, ...junk], now - min, now), true);
});

test('ids go in receipts of at most MAX_IDS', () => {
  assert.deepEqual(batches([]), []);
  assert.deepEqual(batches(['a']), [['a']]);
  const ids = Array.from({ length: 2 * MAX_IDS + 1 }, (_, i) => String(i));
  assert.deepEqual(batches(ids).map((b) => b.length), [MAX_IDS, MAX_IDS, 1]);
  assert.deepEqual(batches(ids).flat(), ids);
});

// An engine with no network that records what it asks its server.
function readingEngine(extra = {}) {
  const d = 24 * 60 * min;
  const t = Date.now();
  const incoming = (n) => Array.from({ length: n }, (_, i) => ({ id: 'm' + i, dir: 'in', kind: 'text', text: 'x', at: t - d, received: t - d + i }));
  const data = {
    v: 1, retention: 0, pins: {}, people: [], notices: [], outbox: [], read: {}, readFrom: t - 2 * d,
    orgs: { 'beta.example': { name: 'Beta LLC', key: 'k' } },
    me: { address: 'aylin@alpha.example', name: 'Aylin', domain: 'alpha.example', server: 'mohur.alpha.example', orgName: 'Alpha LLC', orgKey: 'o', device: 1 },
    convs: { 'kamran@beta.example': incoming(2 * MAX_IDS + 1), 'leyla@beta.example': incoming(3), 'murad@beta.example': incoming(3) },
    ...extra,
  };
  const asked = [];
  const app = new Engine({ data, save: async () => {} }, null, { appVersion: '0.1.4' });
  app.api = async (method, p) => { asked.push(p); throw new Error('offline'); };
  return { app, data, asked };
}

test('reading tells the other person once, in batches, and never someone blocked or gone', async () => {
  const { app, data, asked } = readingEngine({ blocked: { 'leyla@beta.example': Date.now() }, left: { 'murad@beta.example': { name: 'Murad', at: Date.now() } } });
  assert.equal(await app.markRead('kamran@beta.example'), true);
  // Each batch tries to reach Kamran's keys; none here gets further.
  assert.deepEqual(asked, Array(3).fill('/api/v1/keys?address=kamran%40beta.example'));
  assert.equal(data.read['kamran@beta.example'], data.convs['kamran@beta.example'].at(-1).received);
  asked.length = 0;
  assert.equal(await app.markRead('kamran@beta.example'), false, 'nothing new was seen');
  // A blocked person and someone who left are not told; the mark still moves.
  assert.equal(await app.markRead('leyla@beta.example'), true);
  assert.equal(await app.markRead('murad@beta.example'), true);
  assert.deepEqual(asked, []);
  assert.ok(data.read['leyla@beta.example'] && data.read['murad@beta.example']);
  // Only what arrived since the last mark is told.
  data.convs['kamran@beta.example'].push({ id: 'new', dir: 'in', kind: 'text', text: 'x', at: Date.now(), received: Date.now() });
  assert.equal(await app.markRead('kamran@beta.example'), true);
  assert.equal(asked.length, 1);
});

test('an app its organization removed tells no one it read anything', async () => {
  const { app, asked } = readingEngine({ removed: { text: 'Alpha LLC removed you from Mohur on 1 December 2026.', at: Date.now() } });
  assert.equal(await app.markRead('kamran@beta.example'), true);
  assert.deepEqual(asked, []);
});
