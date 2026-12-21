// People no longer listed, and what someone who left sent before: their
// conversations stay to be read, and say why nothing can be sent (C56, C66,
// C37); a message sent before they left, from a computer this app had not
// seen yet, still opens (C72). Real libsignal keys; the server is played by
// the test (testing/world.mjs).
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import { world, aylin, nigar, alpha, names, DAY } from '../testing/world.mjs';
import { sign, ContextLeft } from '../src/core/proto.mjs';

const departure = (address, secs) => ({ address, name: names[address], left: secs, sig: sign(alpha.privateKey, ContextLeft, address, names[address], String(secs)) });

// row is how Aylin's app lists someone, or null.
const row = (s, address) => {
  const p = s.A.e.snapshot().people.find((x) => x.address === address);
  return p ? { name: p.name, away: p.away, awayOrg: p.awayOrg, left: Boolean(p.left), unread: p.unread } : null;
};

// talked has Nigar write to Aylin once.
async function talked() {
  const s = world();
  await s.A.e.syncContacts();
  await s.N1.e.syncContacts();
  await s.N1.e.sendText(aylin, 'Salam.');
  await s.A.e.pollOnce();
  return s;
}

const LEFT_LINE = /^Nigar Quliyeva left Alpha LLC on .+\. It was confirmed by alpha\.example\.$/;
const ADDED = 'Nigar Quliyeva added a device. It was confirmed by alpha.example.';
const DROPPED = 'A message could not be opened and was dropped.';

test('a colleague no longer listed, whose departure this app missed, stays listed to be read', async () => {
  const s = await talked();
  delete s.listed[nigar];
  await s.A.e.syncContacts();
  assert.deepEqual(row(s, nigar), { name: 'Nigar Quliyeva', away: true, awayOrg: false, left: false, unread: 1 });
  assert.deepEqual(s.A.texts(nigar), ['in: Salam.']);
  // A record of this organization among the partners, as an odd vault may
  // hold, is never taken for a partner no longer listed.
  s.A.e.vault.data.orgs['alpha.example'] = { name: 'Alpha LLC', key: alpha.key, blocked: false, off: true };
  assert.equal(row(s, nigar).awayOrg, false);
  // An odd record among the partners stops nothing.
  s.A.e.vault.data.orgs['odd.example'] = null;
  await s.A.e.syncContacts();
  assert.equal(s.A.e.vault.data.orgs['alpha.example'].off, true);
});

test('a stranger\'s message that could not be opened leaves nothing, and a conversation of notices alone is not listed', async () => {
  const s = world();
  await s.A.e.syncContacts();
  const murad = 'murad@alpha.example';
  s.box[`${aylin}.1`].push({ id: crypto.randomUUID(), from: murad, fromDevice: 1, fromCert: null, type: 2, body: 'AA' });
  await s.A.e.pollOnce();
  assert.deepEqual([s.A.texts(murad), Object.hasOwn(s.A.e.vault.data.convs, murad)], [[], false]);
  assert.match(s.A.logged.at(-1), /^a message from murad@alpha\.example could not be opened: /);
  s.A.e.vault.data.convs[murad] = [{ id: 'Y'.repeat(22), dir: 'system', kind: 'notice', text: DROPPED, at: s.now, received: s.now }];
  assert.equal(row(s, murad), null);
  // Nor is one under a name that is no address, as an odd vault may hold.
  s.A.e.vault.data.convs['not an address'] = [{ id: 'X'.repeat(22), dir: 'in', kind: 'text', text: 'x', at: s.now, received: s.now }];
  assert.deepEqual(s.A.e.snapshot().people.map((p) => p.address), [nigar]);
  // A conversation that holds a message is listed, under the address when
  // nothing confirms a name.
  const s2 = await talked();
  delete s2.listed[nigar];
  await s2.A.e.syncContacts();
  delete s2.A.e.vault.data.pins[nigar];
  assert.deepEqual(row(s2, nigar), { name: nigar, away: true, awayOrg: false, left: false, unread: 1 });
});

// goodbye has Nigar write to Aylin from a computer Aylin's app never saw
// listed, certified at issued(when she leaves), and then leave. Aylin's app,
// off all week, reads its contacts first and then its mail, after more.
async function goodbye(issued, more = 0) {
  const s = await talked();
  const left = Math.floor(s.now / 1000);
  const N3 = s.add(nigar, 3, false, issued(left));
  await N3.e.syncContacts();
  await N3.e.sendText(aylin, 'Goodbye, everyone.');
  delete s.listed[nigar];
  s.left = [departure(nigar, left)];
  await s.A.e.syncContacts();
  assert.match(s.A.texts(nigar).at(-1), LEFT_LINE);
  s.now += more;
  const sends = s.A.sends.length;
  await s.A.e.pollOnce();
  return { s, sent: s.A.sends.length - sends };
}

test('a goodbye from a computer certified before the person left opens, and nothing is sent back', async () => {
  for (const issued of [(left) => left - 3600, (left) => left]) {
    const { s, sent } = await goodbye(issued);
    assert.deepEqual(s.A.texts(nigar).slice(-2), [ADDED, 'in: Goodbye, everyone.']);
    assert.deepEqual(row(s, nigar), { name: 'Nigar Quliyeva', away: false, awayOrg: false, left: true, unread: 2 });
    assert.equal(s.A.e.snapshot().people.filter((p) => p.address === nigar).length, 1, 'listed once');
    // No receipt, and nothing can be written.
    assert.equal(sent, 0);
    assert.equal(s.A.e.vault.data.outbox.length, 0);
    await assert.rejects(s.A.e.sendText(nigar, 'Good luck.'), /^Error: Nigar Quliyeva left Alpha LLC on .+\. You can still read your conversation\.$/);
    assert.deepEqual(s.A.pins(nigar).sort(), [1, 2, 3]);
  }
});

test('a computer certified after the person left, or with a time that is not one, is refused', async () => {
  for (const issued of [(left) => left + 1, (left) => left + DAY, (left) => String(left - 60), () => null, (left) => left - 0.5]) {
    const { s, sent } = await goodbye(issued);
    assert.equal(s.A.texts(nigar).at(-1), DROPPED, String(issued));
    assert.equal(s.A.texts(nigar).includes('in: Goodbye, everyone.'), false);
    assert.deepEqual(s.A.pins(nigar).sort(), [1, 2]);
    assert.equal(sent, 0);
  }
});

test('a goodbye that comes more than 31 days after the person left is refused, as from any device they no longer have', async () => {
  const { s } = await goodbye((left) => left - 60, 31 * DAY + 60000);
  assert.equal(s.A.texts(nigar).at(-1), 'A message came from a device that Nigar Quliyeva no longer has. It was refused.');
  assert.equal(s.A.texts(nigar).includes('in: Goodbye, everyone.'), false);
});
