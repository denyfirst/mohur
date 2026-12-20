// Delivery and read receipts, as one person's app tells the other's. A
// receipt names one's own messages by id and carries the time on the other
// side. That time is believed only between when the message was sent and
// when the receipt arrived, so a wrong clock or a false time stays within
// what this computer saw itself. The first time given for a message stays.

// At most this many ids per receipt, both ways.
export const MAX_IDS = 500;

// A message marked as not sent can still have arrived, as when the answer to
// its sending was lost on the way back; its receipt then shows it.
const RANK = { failed: 0, sending: 1, waiting: 2, sent: 3, delivered: 4, read: 5 };

// within is a time someone else gave, no earlier than low and no later than
// high; high when it is not a time at all.
export const within = (t, low, high) => (typeof t === 'number' && Number.isFinite(t) ? Math.min(Math.max(t, low), high) : high);

// applyReceipt marks one's own messages in a conversation as delivered or
// read, and reports whether anything changed. A message marked as not sent
// takes a receipt too, which shows it arrived after all; none moves a message
// back.
export function applyReceipt(conv, kind, ids, at, now = Date.now()) {
  if ((kind !== 'delivered' && kind !== 'read') || !Array.isArray(conv) || !Array.isArray(ids)) return false;
  const named = new Set(ids.slice(0, MAX_IDS));
  let changed = false;
  for (const m of conv) {
    if (m.dir !== 'out' || !named.has(m.id) || !Object.hasOwn(RANK, m.status)) continue;
    const sent = typeof m.at === 'number' && m.at <= now ? m.at : now;
    const before = RANK[m.status];
    if (kind === 'delivered') {
      if (before < RANK.delivered) { m.deliveredAt = within(at, sent, now); m.status = 'delivered'; changed = true; }
      continue;
    }
    if (before < RANK.read) {
      m.readAt = within(at, typeof m.deliveredAt === 'number' ? m.deliveredAt : sent, now);
      // Read is delivered too; a delivery receipt that never came is taken as
      // the moment it was read.
      if (before < RANK.delivered) m.deliveredAt = m.readAt;
      m.status = 'read';
      changed = true;
    }
  }
  return changed;
}

// batches splits ids into receipts of at most MAX_IDS.
export function batches(ids) {
  const out = [];
  for (let i = 0; i < ids.length; i += MAX_IDS) out.push(ids.slice(i, i + MAX_IDS));
  return out;
}
