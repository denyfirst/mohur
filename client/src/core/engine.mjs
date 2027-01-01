// The Mohur engine: everything the app does except drawing it. It holds the
// person's keys, talks only to their own organization's server, and uses
// libsignal unchanged for every message. It runs in Electron's main process
// and in plain Node for tests; the window only ever sees snapshot().
import crypto from 'node:crypto';
import { EventEmitter } from 'node:events';
import fs from 'node:fs/promises';
import path from 'node:path';
import { domainToASCII } from 'node:url';
import * as Signal from '@signalapp/libsignal-client';
import { b64, unb64, sign, ContextSession, ContextLink, ContextRemove, readTXT, TXTError, checkOrgDoc, checkCert, checkDeparture, day, parseAddress, domainOK, linkNumber, MAX_DEVICE_ID } from './proto.mjs';
import { HttpError, Unreachable } from './net.mjs';
import { actsAlone, canRun, cleanFileName, cutName, MAX_NAME } from './files.mjs';
import { applyReceipt, batches, within, MAX_IDS } from './receipts.mjs';
import { DAY, heard, passed, whole } from './time.mjs';

// One-time prekeys. A batch of 100 goes up when the server holds fewer than
// 20 of this device's, and a server holds at most 200. One the server no
// longer holds was handed out, and someone may still write with it: it is
// kept as long as a replaced pair is (KEEP_REPLACED), and of those only the
// 1,000 handed out last, so whoever drains the keys grows the vault no
// further. Ids go from 1 to 2^24 and then start again, past those in use.
const PREKEY_BATCH = 100;
const PREKEY_LOW = 20;
const PREKEY_HELD = 200;
const PREKEY_GONE = 1000;
const PREKEY_LAST_ID = 2 ** 24;
const preKeyId = (n) => Number.isInteger(n) && n >= 1 && n <= PREKEY_LAST_ID;
// A device whose keys did not check out is asked for again after a minute,
// then twice as long each time, at most an hour: each ask spends one of its
// one-time prekeys.
const KEYS_AGAIN_FIRST = 60000;
const KEYS_AGAIN_MOST = 60 * 60000;
const MAX_FILE = 100 * 1024 * 1024;
const FILE_AAD = Buffer.from('mohur/file/v1');
// A file can be saved for as long as servers keep it: the person it was sent
// to, from their server; the sender, from the copy their app kept.
const FILE_DAYS = 30;
// Message and file ids, as apps and servers make them.
const ID = /^[A-Za-z0-9_-]{16,64}$/;
// The reasons a person can give their admin, as the server knows them.
const REPORT_REASONS = ['spam', 'abuse', 'illegal', 'other'];
// How long an organization may have its apps keep messages, in days; 0 is no
// limit. Anything else from a server is ignored.
const RETENTION_DAYS = [0, 365, 180, 90, 30, 7];
// No message was written before this: an earlier time is a wrong clock's, or
// made up.
const FIRST = Date.UTC(2026, 0, 1);
// MAX_HELD_DAYS bounds how long a server may have a removed app hold what it
// hides (S14).
const MAX_HELD_DAYS = 30;
// The signed prekey and its post-quantum partner are replaced every week. A
// replaced pair is kept while a message can still name it: a sender uses a
// session nobody answered for at most 30 days (libsignal's limit), the
// message may then wait on servers 30 days in all, and clocks differ.
const ROTATE_EVERY = 7 * DAY;
const KEEP_REPLACED = 63 * DAY;
// A message that could not go waits in the outbox, in plain text inside the
// vault, and is encrypted again at each try. libsignal opens a message at
// most 25,000 steps ahead in its chain, so tries slow down: 5 seconds after
// the first that failed, then twice as long each time, at most 10 minutes.
// None is made while the server cannot be reached at all.
const RETRY_FIRST = 5000;
const RETRY_MOST = 10 * 60000;
// The contacts are read every minute, and 15 seconds after a read that got
// no answer; mail goes on meanwhile. A partner's key that its DNS record gave
// is kept 5 minutes for a read that comes after the lookup.
const SYNC_EVERY = 60000;
const SYNC_AGAIN = 15000;
// CLOCK_OFF is how far this computer's clock may be from its server's before
// the window says so: five minutes, as Kerberos allows.
const CLOCK_OFF = 5 * 60000;
const DNS_KEEP = 5 * 60000;
// What a message the app was sending when it quit, from before the outbox
// kept such messages, says.
const CLOSED = 'The app closed while this message was being sent. Send it again.';
// The app gives its version to its own server, which asks an app too old for
// it to update. Nothing else learns it.
const APP_VERSION = /^(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})$/;
// A person has at most this many devices. A message is encrypted for each of
// the recipient's, and copied to each of the sender's other ones.
const MAX_DEVICES = 5;
// The devices a person no longer has, by number and identity key, the most
// recent kept per person: a number comes back only with the key it had.
const MAX_GONE = 100;
// What a removed device sent before is taken for this long after it went: mail
// waits on servers for at most 30 days in all, and a day more is for clocks.
const LATE = 31 * DAY;
// Which messages a person deleted is kept for as long as one can still come,
// of this many at most, the last ones.
const DELETED_MOST = 2000;
// A message whose sender this app cannot check now waits in the vault, in
// the order it came, until it can: their organization's key is not
// confirmed by its DNS record yet, or the list could not be read. At most
// this many wait, with this much ciphertext, for this long, as mail waits on
// servers 30 days in all.
const WAITING_MOST = 500;
const WAITING_BYTES = 4 << 20;
const WAITING_DAYS = 30 * DAY;
// What one's own other devices get a copy of.
const COPIED = new Set(['text', 'file']);
// Whom a person blocked is passed whole to their other devices, with when
// each was blocked or unblocked, whenever the set of their devices changed
// and once a week: one added since, or one that missed a change, has it then
// (C70).
const BLOCKS_EVERY = 7 * DAY;
// What a block that was unblocked says about why a message was not sent.
const BLOCKED_BEFORE = 'You blocked this person before this was sent.';
// What is kept of what comes each day (UTC), from one sender and from one
// organization: far more than people write, and far less than would fill a
// computer (S37). What comes past it is opened, so the keys stay in step,
// and not kept.
const SENDER_DAY = { count: 1000, bytes: 4 << 20 };
const DOMAIN_DAY = { count: 5000, bytes: 16 << 20 };
// How much the messages kept may take, by sizeOf: years of heavy use, and
// a vault far smaller than a string can be.
const KEPT_MOST = 256 << 20;
// How many lines a day this app writes about messages of one organization's
// people that it dropped: at most one of a kind in each conversation, and
// this many in all, or people listed one after another would each leave one
// (F6).
const LINES_DAY = 200;
// Of how many people of one organization this app keeps no more than their
// keys once the list names them no longer (F20).
const UNLISTED_MOST = 200;
// What the person hears of a message this computer could not save, and so did
// not send.
const UNSAVED = 'This computer could not save your message, so it was not sent. Check that its disk has room, and send it again.';
// What they hear when it could not save that one was deleted.
const UNDELETED = 'This computer could not save that, so it may be here again when Mohur starts next. Check that its disk has room.';
// How many of a conversation's newest messages the window gets at first,
// and how many more each time it asks for earlier ones.
export const SHOWN = 300;

// Plaintexts are padded to 160-byte steps (ISO/IEC 7816-4), so a message's
// length shows only roughly how long it is.
function pad(buf) {
  const n = Math.ceil((buf.length + 1) / 160) * 160;
  const out = Buffer.alloc(n);
  buf.copy(out);
  out[buf.length] = 0x80;
  return out;
}
function unpad(buf) {
  let i = buf.length - 1;
  while (i >= 0 && buf[i] === 0) i--;
  if (i < 0 || buf[i] !== 0x80) throw new Error('bad padding');
  return buf.subarray(0, i);
}

const addrKey = (a) => `${a.name()}.${a.deviceId()}`;
const newId = () => b64(crypto.randomBytes(16));
const own = (o, k) => (o && Object.hasOwn(o, k) ? o[k] : null);

// cleanText is what a message's text keeps: no control characters but tab
// and line ends, and no lone surrogates, so its JSON is at most twice as long
// as it is.
const cleanText = (s) => s.slice(0, 20000).toWellFormed().replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, '');

// sizeOf is no less than what a kept message takes in the vault: what it says
// counts twice, as in JSON, and the rest of it no more than 400 bytes, 400
// more for a file.
function sizeOf(m) {
  const len = (s) => (typeof s === 'string' ? s.length : 0);
  const f = m.file && typeof m.file === 'object' ? m.file : null;
  return 400 + 2 * (len(m.text) + len(m.reason)) + (f ? 400 + 2 * (len(f.name) + len(f.type) + len(f.local)) : 0);
}

// Unverified is a recipient with no device whose keys check out now: one
// between devices, or one whose keys their organization hands out wrong.
class Unverified extends Error {}

// TooLate is a message from a device its person has no more, that came later
// than any it sent while they had it could.
class TooLate extends Error {}

// Unchecked is a message whose sender this app cannot check now, which waits
// until it can.
class Unchecked extends Error {}

// KeyChanged is our own server giving a key for our organization other than
// the one this computer joined with: nothing is read or sent until that is
// seen to.
class KeyChanged extends Error {}

// troubleOf says what stopped a round of the loop, as the window tells it
// (C101): the network, or the server busy, which passes by itself; a refusal
// from our own server, with its words; our organization's key changed; the
// server's certificate not valid on this computer's date; or a certificate
// this computer does not trust.
const DATE_CODES = new Set(['CERT_HAS_EXPIRED', 'CERT_NOT_YET_VALID']);
const CERT_CODES = /^(ERR_TLS_CERT_ALTNAME_INVALID|HOSTNAME_MISMATCH|DEPTH_ZERO_SELF_SIGNED_CERT|SELF_SIGNED_CERT_IN_CHAIN|UNABLE_TO_GET_ISSUER_CERT(_LOCALLY)?|UNABLE_TO_VERIFY_LEAF_SIGNATURE|UNABLE_TO_DECRYPT_CERT_SIGNATURE|UNABLE_TO_DECODE_ISSUER_PUBLIC_KEY|CERT_[A-Z_]+|INVALID_CA|INVALID_PURPOSE|PATH_LENGTH_EXCEEDED)$/;
export function troubleOf(e) {
  if (e instanceof KeyChanged) return { kind: 'key' };
  if (e instanceof Unreachable && DATE_CODES.has(e.code)) return { kind: 'date' };
  if (e instanceof Unreachable && CERT_CODES.test(e.code)) return { kind: 'certificate' };
  if (e instanceof HttpError && e.status >= 400 && e.status < 500 && ![408, 425, 429].includes(e.status)) return { kind: 'refused', text: String(e.message).slice(0, 300) };
  return { kind: 'network' };
}

// dnsWhy tells a lookup that failed apart as servers do: only DNS saying the
// name, or a TXT record under it, does not exist is no record; a timeout, a
// refusal or no network says nothing of the record (C106).
const dnsWhy = (e) => (e && (e.code === 'ENOTFOUND' || e.code === 'ENODATA') ? 'none' : 'down');

// txtProblem says what is wrong with the DNS record of the domain a person
// joins, and whom to ask.
function txtProblem(domain, why) {
  switch (why) {
    case 'none': return `${domain} has no Mohur DNS record. Ask your admin: they add it on their Domain page.`;
    case 'many': return `${domain} has more than one Mohur DNS record, so it cannot be trusted until your admin deletes all but one. Their Domain page says so.`;
    case 'bad': return `${domain}'s Mohur DNS record cannot be read. Ask your admin to check it on their Domain page.`;
    default: return `DNS did not answer about ${domain}. Check that this computer is connected to the internet, and try again.`;
  }
}

// TakenOut is a send stopped because its item left the outbox on the way: the
// contacts read again showed that the person left, or that their
// organization set up its server again. The message says why already.
class TakenOut extends Error {}

// NotSent is thrown for a message that stays in its conversation as not
// sent. The message says why, so whoever asked for it need not say it again.
export class NotSent extends Error {}

// missedIn is the devices a server says a message leaves out, when that is why
// it refused it: the recipient's under to, this person's other ones under own.
const missedIn = (e) => (e instanceof HttpError && e.status === 409 && e.body && e.body.missing && typeof e.body.missing === 'object' ? e.body.missing : null);

// waitable is a failure for this recipient only, for now: their organization
// cannot be reached, must update Mohur, or is busy, they have no device to
// send to yet, or their devices changed again while the message was tried.
const waitable = (e) => e instanceof Unverified || missedIn(e) !== null || (e instanceof HttpError && (e.status === 502 || e.status === 503));

// waitsFor is what a message that waits says about why: this app's own words,
// or our server's where it says that they are for that. Another failure, such
// as a server that restarts, passes in a moment and says nothing (C156).
const waitsFor = (e) => (e instanceof Unverified || (e instanceof HttpError && e.body && e.body.waits === true) ? reasonOf(e) : '');

// askedAgain words a request that got no answer, for a screen that asks again
// by itself every few seconds.
const askedAgain = (e) => (e instanceof Unreachable ? new Unreachable('Your server cannot be reached now. Asking again…') : e);

// reasonOf is what a message that was not sent says about why.
const NOT_SENT = 'This message could not be sent.';
function reasonOf(e) {
  const text = e instanceof Error && typeof e.message === 'string' ? e.message.trim() : '';
  return (text || NOT_SENT).slice(0, 300);
}

// arrived says that a receipt showed one's own message arrived: whatever is
// heard of it later, it is not one that was not sent (C26).
const arrived = (m) => m.status === 'delivered' || m.status === 'read';

// readCode reads an invite or a link code: the organization's domain, a
// slash and the code, which is compared without case, spaces or dashes. A
// domain told with letters beyond ASCII, such as bücher.de, is read as DNS
// has it (C163).
function readCode(text, wrong) {
  const m = /^\s*([\p{L}\p{M}\p{N}.-]{1,253})\/([A-Za-z2-7 -]{16,64})\s*$/u.exec(String(text || ''));
  const domain = m ? domainToASCII(m[1].toLowerCase()) : '';
  if (!domainOK(domain)) throw new Error(wrong);
  return { domain, code: m[2].replace(/[\s-]/g, '').toUpperCase() };
}

// emptied reports whether what an app set aside to join again has no
// conversation to bring back or to delete.
function emptied(k) {
  return !Object.values((k.held || k).convs || {}).some((c) => c.length);
}

// heldOf reads for how many days, and with which words, a server says this
// computer holds what it has after another of the person's removed it. Null
// when it says nothing of the kind: then everything goes at once.
function heldOf(h) {
  if (!h || !Number.isInteger(h.days) || h.days < 1 || h.days > MAX_HELD_DAYS || typeof h.text !== 'string' || !h.text || h.text.length > 1000) return null;
  return { days: h.days, text: h.text };
}

// deviceName is a computer's name as the window may show it: without control,
// invisible or direction characters, and not too long.
function deviceName(s) {
  return [...String(s || '').replace(/\p{C}/gu, '').trim()].slice(0, 60).join('') || 'Computer';
}

// newKeysLookRight checks the shape of the keys a new computer sent.
function newKeysLookRight(identityKey, authKey) {
  try {
    const ik = unb64(identityKey);
    return ik.length === 33 && ik[0] === 5 && unb64(authKey).length === 32;
  } catch {
    return false;
  }
}

// had is when this computer got a message, or wrote it: what an organization's
// choice of how long apps keep messages counts from.
const had = (m) => m.received || m.at;

// migrateRead turns the times up to which conversations were read, as apps up
// to 0.2.0 kept them, into a mark on each message seen (C28).
function migrateRead(d) {
  if (!d.read) return;
  for (const [address, conv] of Object.entries(d.convs || {})) {
    const mark = own(d.read, address) || d.readFrom || 0;
    for (const m of conv) if (m.dir === 'in' && (had(m) || 0) <= mark) m.seen = true;
  }
  delete d.read;
  delete d.readFrom;
}

// newestIn is the latest time a vault knows of, from before apps kept the
// time their server gave: it was at least that late.
function newestIn(parts) {
  const times = [];
  for (const d of parts) {
    times.push(d.me && d.me.joined, d.removed && d.removed.at);
    for (const conv of Object.values(d.convs || {})) for (const m of conv) times.push(m.dir === 'in' ? m.received : m.at);
  }
  return times.reduce((t, x) => (Number.isFinite(x) ? Math.max(t, x) : t), 0);
}

// migratePins turns pins from before a person could have several devices,
// which name one device each, into sets, and gives the devices no longer
// listed, which were kept by their key alone, the time now as when they went.
function migratePins(pins, now) {
  for (const [address, p] of Object.entries(pins || {})) {
    if (p && !p.devices && Number.isInteger(p.device)) {
      pins[address] = { name: p.name, devices: { [p.device]: { identityKey: p.identityKey, issued: p.issued } }, gone: {} };
    }
    for (const [id, key] of Object.entries((p && p.gone) || {})) {
      if (typeof key === 'string') p.gone[id] = { identityKey: key, at: now };
    }
  }
}

// ── libsignal stores over the vault ───────────────────────────────────────

class Stores {
  constructor(engine) { this.e = engine; }
  get s() { return this.e.vault.data.signal; }
}

class SessionStore extends Signal.SessionStore {
  constructor(st) { super(); this.st = st; }
  async saveSession(a, record) { this.st.s.sessions[addrKey(a)] = b64(record.serialize()); }
  async getSession(a) {
    const v = this.st.s.sessions[addrKey(a)];
    return v ? Signal.SessionRecord.deserialize(unb64(v)) : null;
  }
  async getExistingSessions(addresses) {
    return Promise.all(addresses.map(async (a) => {
      const r = await this.getSession(a);
      if (!r) throw new Error('session missing');
      return r;
    }));
  }
}

// IdentityStore trusts exactly the identity key in the device certificate the
// organization signed and the app accepted (Engine.acceptCert). There is no
// trust on first use and no way for a message to introduce its own key.
class IdentityStore extends Signal.IdentityKeyStore {
  constructor(st) { super(); this.st = st; }
  async getIdentityKey() { return Signal.PrivateKey.deserialize(unb64(this.st.e.vault.data.me.identity)); }
  async getLocalRegistrationId() { return this.st.e.vault.data.me.registrationId; }
  // A device its organization no longer lists is still trusted, under the
  // key it had, for what it sent before; nothing is encrypted for it.
  #pinned(a) {
    const pin = own(this.st.e.vault.data.pins, a.name());
    const dev = own(pin && pin.devices, a.deviceId()) || own(pin && pin.gone, a.deviceId());
    return dev ? dev.identityKey : null;
  }
  async saveIdentity(a, key) {
    return this.#pinned(a) === b64(key.serialize()) ? Signal.IdentityChange.NewOrUnchanged : Signal.IdentityChange.ReplacedExisting;
  }
  async isTrustedIdentity(a, key) { return this.#pinned(a) === b64(key.serialize()); }
  async getIdentity(a) {
    const k = this.#pinned(a);
    return k ? Signal.PublicKey.deserialize(unb64(k)) : null;
  }
}

class PreKeyStore extends Signal.PreKeyStore {
  constructor(st) { super(); this.st = st; }
  async savePreKey(id, r) { this.st.s.prekeys[id] = b64(r.serialize()); }
  async getPreKey(id) {
    const v = this.st.s.prekeys[id];
    if (!v) throw new Error('prekey missing');
    return Signal.PreKeyRecord.deserialize(unb64(v));
  }
  async removePreKey(id) {
    delete this.st.s.prekeys[id];
    if (this.st.s.preKeyAt) delete this.st.s.preKeyAt[id];
  }
}

class SignedPreKeyStore extends Signal.SignedPreKeyStore {
  constructor(st) { super(); this.st = st; }
  async saveSignedPreKey(id, r) { this.st.s.signed[id] = b64(r.serialize()); }
  async getSignedPreKey(id) {
    const v = this.st.s.signed[id];
    if (!v) throw new Error('signed prekey missing');
    return Signal.SignedPreKeyRecord.deserialize(unb64(v));
  }
}

// The PQ prekey is a last-resort key that may serve several sessions; each
// (key, signed key, base key) combination is accepted once.
class KyberStore extends Signal.KyberPreKeyStore {
  constructor(st) { super(); this.st = st; }
  async saveKyberPreKey(id, r) { this.st.s.kyber[id] = b64(r.serialize()); }
  async getKyberPreKey(id) {
    const v = this.st.s.kyber[id];
    if (!v) throw new Error('PQ prekey missing');
    return Signal.KyberPreKeyRecord.deserialize(unb64(v));
  }
  async markKyberPreKeyUsed(id, signedId, baseKey) {
    const use = `${id}:${signedId}:${b64(baseKey.serialize())}`;
    const used = this.st.s.kyberUsed;
    if (used.includes(use)) throw new Error('PQ prekey reuse');
    used.push(use);
    if (used.length > 5000) used.splice(0, used.length - 5000);
  }
}

// ── The engine ────────────────────────────────────────────────────────────

export class Engine extends EventEmitter {
  constructor(vault, net, { label = 'Computer', log = () => {}, appVersion, clock = () => Date.now(), ticks = () => performance.now() } = {}) {
    super();
    if (appVersion !== undefined && !APP_VERSION.test(appVersion)) throw new Error('The app version must look like 0.1.0.');
    this.appVersion = appVersion;
    // clock is this computer's clock, which anyone may set, also back. ticks
    // only goes on, and no one sets it: every wait is measured by it, so a
    // clock put back keeps nothing waiting (C103). Tests move both.
    this.clock = clock;
    this.ticks = ticks;
    // outdated is the server's request to update, while it refuses this app.
    this.outdated = '';
    this.vault = vault;
    this.net = net;
    this.label = label;
    this.log = log;
    this.token = null;
    this.running = false;
    this.queue = Promise.resolve();
    const st = new Stores(this);
    this.sessions = new SessionStore(st);
    this.identity = new IdentityStore(st);
    this.prekeys = new PreKeyStore(st);
    this.signed = new SignedPreKeyStore(st);
    this.kyber = new KyberStore(st);
    // What is set aside to join again is migrated too, and what is held.
    for (const at of this.#parts()) {
      migratePins(at.pins, this.clock());
      migrateRead(at);
    }
    this.#since = { clock: this.clock(), ticks: this.ticks() };
    const d = vault.data;
    if (d && !d.time) {
      const at = newestIn(this.#parts()) || this.clock();
      d.time = heard(at, Math.min(at, this.clock()));
    }
    // An older app kept waiting what no longer goes: what was for someone
    // blocked since, and, once removed, what read marks it passed on.
    if (d && d.me && Array.isArray(d.outbox)) {
      for (const address of Object.keys(d.blocked || {})) this.#notSentTo(address, BLOCKED_BEFORE);
      if (d.removed) this.#onlyMessages();
    }
  }

  // #parts is every set of conversations this app holds: what the window
  // shows, what it hides for a while after it was removed, and what it set
  // aside to join again.
  #parts() {
    const d = this.vault.data;
    const kept = d && d.kept;
    return [d, d && d.held, kept, kept && kept.held].filter(Boolean);
  }

  get joined() { return Boolean(this.vault.data && this.vault.data.me); }
  get me() { return this.vault.data.me; }

  // serial runs f after every earlier engine operation, so libsignal state is
  // never touched by two operations at once.
  serial(f) {
    const run = this.queue.then(f, f);
    this.queue = run.catch(() => {});
    return run;
  }

  changed() { this.emit('update'); }

  // ── How late it is ──
  //
  // Two clocks say how late it is: this computer's, and its server's, carried
  // on from the last answer (time.mjs). Deleting by age waits until both say
  // it is time, so neither a wrong clock here nor one there loses a message
  // (C69); what an age counts from is taken from the later one, for the same
  // reason. The server decides nothing else by its clock: what messages say
  // about when they were written, and how long keys last, go by this
  // computer's, or it could date what people write and keep old keys alive.

  #heard = (t) => {
    if (!this.joined) return;
    this.vault.data.time = heard(t, this.clock());
    this.#since = { clock: this.clock(), ticks: this.ticks() };
    // The window hears of a clock that moved by CLOCK_OFF since it last
    // heard, as one that comes to be off, or is set right, does; not of
    // every answer.
    const off = this.#clockOff();
    if (Math.abs(off - this.#clockTold) >= CLOCK_OFF) {
      this.#clockTold = off;
      this.changed();
    }
  };

  // #clockOff is how far this computer's clock was ahead of its server's, or
  // behind it when below 0, at the server's last answer: the times on
  // messages follow this computer's clock, so the window says so when it is
  // CLOCK_OFF or more. 0 otherwise. Days the app was closed for, with no
  // server to ask since, do not make a right clock wrong, so they count in
  // full here (F17), unless the clock is known to have jumped.
  #clockOff() {
    const t = this.vault.data && this.vault.data.time;
    const off = t && Number.isFinite(t.clock) && Number.isFinite(t.at) ? t.clock - (this.#jumped() ? t.at : whole(t)) : 0;
    return Math.abs(off) >= CLOCK_OFF ? off : 0;
  }

  // #jumped says whether this computer's clock moved ahead by more than the
  // time that passed, by the counter no one sets, since the app started or
  // last heard its server: someone set it, or it is wrong. What passed while
  // the app was closed no counter tells.
  #jumped() {
    const s = this.#since;
    return (this.clock() - s.clock) - (this.ticks() - s.ticks) >= CLOCK_OFF;
  }

  #since = { clock: 0, ticks: 0 };

  #clockTold = 0;

  #bothClocks() {
    const now = this.clock();
    const { time } = this.vault.data || {};
    return [now, time ? passed(time, now).at : now];
  }

  #earliest() { return Math.min(...this.#bothClocks()); }
  #latest() { return Math.max(...this.#bothClocks()); }

  // #dated is the time to give what the person decides now, which their other
  // computers compare with what was decided there: the earlier clock, with
  // the days this app was closed for counted in full. Counted as one, a
  // decision after a week away would lose to one made in that week (F15). A
  // clock known to have jumped dates nothing so far ahead.
  #dated() {
    const now = this.clock();
    const { time } = this.vault.data || {};
    return time && !this.#jumped() ? Math.min(now, whole(passed(time, now))) : this.#earliest();
  }

  // #tick carries the server's time on, and reports whether that is worth
  // saving.
  #tick() {
    const d = this.vault.data;
    if (!d || !d.time || Math.abs(this.clock() - d.time.clock) < 60 * 60000) return false;
    d.time = passed(d.time, this.clock());
    return true;
  }

  // #noFuture takes back times later than both clocks say it is: a clock that
  // was ahead wrote them, and what they date would stay for too long. It
  // reports whether there were any.
  #noFuture() {
    const now = this.#latest();
    let changed = false;
    const set = (o, k, t) => {
      if (o[k] === t) return;
      o[k] = t;
      changed = true;
    };
    for (const d of this.#parts()) {
      for (const conv of Object.values(d.convs || {})) {
        for (const m of conv) {
          if (m.received > now) set(m, 'received', now);
          set(m, 'at', within(m.at, FIRST, m.received || now));
        }
      }
      for (const w of Array.isArray(d.waiting) ? d.waiting : []) if (w && w.received > now) set(w, 'received', now);
      for (const g of Array.isArray(d.deleted) ? d.deleted : []) if (g.at > now) set(g, 'at', now);
      for (const pin of Object.values(d.pins || {})) {
        for (const g of Object.values((pin && pin.gone) || {})) if (g.at > now) set(g, 'at', now);
        if (pin && pin.missing > now) set(pin, 'missing', now);
      }
      // A block's time may be up to a day later (#setBlock). Only one more
      // than a day past that is from a clock that was ahead.
      for (const m of [d.blocked, d.unblocked]) {
        for (const [a, t] of Object.entries(m || {})) if (t > now + 2 * DAY) set(m, a, now + DAY);
      }
      const s = d.signal || {};
      for (const r of s.retired || []) if (r.at > now) set(r, 'at', now);
      for (const k of Object.values(s.preKeyAt || {})) if (k.gone > now) set(k, 'gone', now);
    }
    return changed;
  }

  // ── Organization verification ──

  // verifyOrg finds an organization from its domain exactly as servers do:
  // the TXT record, a certificate for its server and its signed document must
  // all name the same key. A record that gives no key says why, as servers
  // do, and DNS that did not answer is no missing record (C106).
  async verifyOrg(domain) {
    let txt;
    try {
      txt = readTXT(await this.net.txt('_mohur.' + domain), domain);
    } catch (e) {
      throw new Error(txtProblem(domain, e instanceof TXTError ? e.why : dnsWhy(e)));
    }
    let doc;
    try {
      doc = await this.net.request('GET', `https://${txt.server}/.well-known/mohur`, { limit: 16 << 10 });
    } catch {
      throw new Error(`The Mohur server of ${domain} could not be reached securely.`);
    }
    if (!checkOrgDoc(doc) || doc.domain !== domain || doc.server !== txt.server || doc.key !== txt.key) {
      throw new Error(`${domain}'s DNS record and server do not agree.`);
    }
    return doc;
  }

  // ── Joining ──

  static parseInvite(text) {
    return readCode(text, 'That does not look like a Mohur invite. It looks like company.com/ABCD-EFGH-…');
  }

  // previewInvite verifies the organization an invite is for, before joining.
  async previewInvite(text) {
    const { domain } = Engine.parseInvite(text);
    const doc = await this.verifyOrg(domain);
    return { domain: doc.domain, name: doc.name, server: doc.server, ...this.#againstKept(doc) };
  }

  // #againstKept says what joining this organization does to conversations
  // set aside to join again: 'other' deletes them, 'new-key' brings them back
  // but trusts its people afresh, as the organization's key is not the one
  // this app knew.
  #againstKept(doc) {
    const k = this.vault.data && this.vault.data.kept;
    if (!k || !k.me) return {};
    const kept = { org: k.me.orgName, domain: k.me.domain };
    if (doc.domain !== k.me.domain) return emptied(k) ? {} : { kept, keptFate: 'other' };
    return { kept, keptFate: doc.key === k.me.orgKey ? 'same' : 'new-key' };
  }

  async join(text) {
    if (this.joined) throw new Error('This app has already joined.');
    const { domain, code } = Engine.parseInvite(text);
    const invite = `${domain}/${code}`;
    const doc = await this.verifyOrg(domain);
    // The same invite again, after an answer that never came, goes with the
    // same keys: the server then answers with the certificate it made for
    // them, and a new computer is never made twice from one invite.
    const p = this.vault.data && this.vault.data.pending;
    let body = p && !p.link && p.invite === invite && p.server === doc.server && p.orgKey === doc.key ? p.join : null;
    if (!body) {
      const keys = await this.#newDevice(domain, doc);
      body = { invite, label: this.label, ...keys };
      Object.assign(this.vault.data.pending, { invite, join: body });
      await this.vault.save();
    }
    const res = await this.net.request('POST', `https://${doc.server}/api/v1/join`, { body, app: this.appVersion });
    return this.#joined(res.cert);
  }

  // #newDevice makes this computer's keys and keeps them, not joined yet, and
  // returns their public halves as a server takes them.
  async #newDevice(domain, doc) {
    const identity = Signal.PrivateKey.generate();
    const registrationId = crypto.randomInt(1, 16380);
    const auth = crypto.generateKeyPairSync('ed25519');
    const identityKey = b64(identity.getPublicKey().serialize());
    const authKey = b64(auth.publicKey.export({ format: 'der', type: 'spki' }).subarray(12));
    // What this app set aside to join again waits until it has joined.
    const kept = this.vault.data && this.vault.data.kept;
    this.vault.data = {
      v: 1,
      ...(kept ? { kept, time: this.vault.data.time } : {}),
      me: null,
      pending: { domain, server: doc.server, orgKey: doc.key, orgName: doc.name, identityKey, authKey },
      signal: { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 },
      identityPriv: b64(identity.serialize()),
      registrationId,
      authPriv: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })),
      pins: {},
      orgs: { [domain]: { name: doc.name, key: doc.key } },
      people: [],
      convs: {},
      outbox: [],
      notices: [],
    };
    await this.#makePair(identity, 1);
    const preKeys = await this.#newPreKeys();
    await this.vault.save();
    return { identityKey, authKey, registrationId, ...(await this.#pair(1)), preKeys };
  }

  // #joined checks the certificate the organization signed for this computer
  // and keeps it: the app is then joined.
  async #joined(cert) {
    const d = this.vault.data;
    const p = d.pending;
    if (!checkCert(cert, p.orgKey, p.domain) || cert.identityKey !== p.identityKey || cert.authKey !== p.authKey) {
      throw new Error('The server returned a certificate that does not match this device.');
    }
    d.me = { address: cert.address, name: cert.name, device: cert.device, domain: p.domain, server: p.server, orgKey: p.orgKey, orgName: p.orgName, cert,
      identity: d.identityPriv, registrationId: d.registrationId, auth: d.authPriv, joined: this.clock() };
    delete d.pending; delete d.identityPriv; delete d.authPriv;
    d.pins[cert.address] = { name: cert.name, devices: { [cert.device]: { identityKey: cert.identityKey, issued: cert.issued } }, gone: {} };
    this.#takeBack(d);
    // What was set aside goes now, its old keys with it, and what was not
    // taken back for good.
    if (d.kept) this.#renewKey = true;
    delete d.kept;
    await this.#saveVault();
    this.changed();
    return { address: cert.address, name: cert.name, org: p.orgName };
  }

  // ── Joining again ──
  //
  // An app its server removed, or no longer knows, can join again: with a new
  // invite, or with a code from another of the person's computers. It sets
  // what it holds aside first, and takes the conversations back once it has
  // joined the same organization; until then the person can go back to
  // reading them.

  async joinAgain() {
    return this.serial(async () => {
      const d = this.vault.data;
      if (!this.joined) throw new Error('This app is joining already.');
      if (!d.removed && !d.unknown) throw new Error('This app is still part of its organization.');
      this.running = false;
      this.token = null;
      const { again, ...kept } = d;
      this.vault.data = { ...(again || { v: d.v, me: null }), kept, time: d.time };
      await this.vault.save();
      this.changed();
    });
  }

  // backToKept returns to what was set aside, unjoined as before. Keys that
  // may have gone out with an invite or a code are set aside in turn, for
  // when the person joins again after all: the server may have added this
  // computer with them, its answer lost, and takes the same invite only with
  // the same keys (F19). They go once the app joined, or its server knows it
  // again.
  async backToKept() {
    return this.serial(async () => {
      const { kept, time, ...rest } = this.vault.data || {};
      if (!kept) throw new Error('There is nothing to go back to.');
      const p = rest.pending;
      const again = p && (p.join || p.ask) ? rest : null;
      // As after forgetLink: with a code, the person enters it again.
      if (again) delete p.link;
      this.vault.data = { ...kept, time, ...(again ? { again } : {}) };
      await this.vault.save();
      this.changed();
    });
  }

  // #takeBack brings back what was set aside, into the data of the computer
  // that just joined, when it joined the same organization: conversations,
  // who left, who is blocked and unblocked, and the keys this app trusted for people, so a
  // changed key is still noticed. A new key for the organization itself
  // drops what was trusted under the old one. This computer's old self, its
  // sessions and what waited to go out stay behind; those messages show as
  // not sent. Another organization gets nothing.
  #takeBack(d) {
    const was = d.kept;
    if (!was || !was.me || was.me.domain !== d.me.domain) return;
    if (was.held && this.#latest() >= was.held.until) return;
    const sameKey = was.me.orgKey === d.me.orgKey;
    // What another of the person's computers made this one hide is in held.
    const k = was.held || was;
    const convs = k.convs || {};
    for (const conv of Object.values(convs)) {
      for (const m of conv) if (m.dir === 'out' && (m.status === 'sending' || m.status === 'waiting')) m.status = 'failed';
    }
    d.convs = convs;
    if (k.left) d.left = k.left;
    if (k.blocked) d.blocked = k.blocked;
    if (k.unblocked) d.unblocked = k.unblocked;
    if (k.deleted) d.deleted = k.deleted;
    if (RETENTION_DAYS.includes(k.retention)) d.retention = k.retention;
    for (const [address, pin] of Object.entries(k.pins || {})) {
      if (address === was.me.address || Object.hasOwn(d.pins, address)) continue;
      let domain;
      try { ({ domain } = parseAddress(address)); } catch { continue; }
      if (domain === d.me.domain && !sameKey) continue;
      d.pins[address] = pin;
    }
    for (const [domain, o] of Object.entries(k.orgs || {})) {
      if (domain !== d.me.domain) d.orgs[domain] = o;
    }
  }

  // #makePair makes and keeps a signed prekey and a post-quantum prekey under
  // one id, both signed with the identity key.
  async #makePair(identity, id) {
    const at = this.clock();
    const priv = Signal.PrivateKey.generate();
    const sig = identity.sign(priv.getPublicKey().serialize());
    await this.signed.saveSignedPreKey(id, Signal.SignedPreKeyRecord.new(id, at, priv.getPublicKey(), priv, sig));
    const kem = Signal.KEMKeyPair.generate();
    const kemSig = identity.sign(kem.getPublicKey().serialize());
    await this.kyber.saveKyberPreKey(id, Signal.KyberPreKeyRecord.new(id, at, kem, kemSig));
  }

  // #pair is a kept pair as the server takes it.
  async #pair(id) {
    const s = await this.signed.getSignedPreKey(id);
    const k = await this.kyber.getKyberPreKey(id);
    return {
      signedPreKey: { id, pub: b64(s.publicKey().serialize()), sig: b64(s.signature()) },
      kyberPreKey: { id, pub: b64(k.publicKey().serialize()), sig: b64(k.signature()) },
    };
  }

  // #newPreKeys makes a batch of one-time prekeys and keeps them, with when
  // each was made. An id is never one this computer still keeps, or one its
  // server holds.
  async #newPreKeys(held = new Set()) {
    const s = this.vault.data.signal;
    const at = (s.preKeyAt ||= {});
    const made = this.clock();
    let next = preKeyId(s.nextPreKey) ? s.nextPreKey : 1;
    const out = [];
    while (out.length < PREKEY_BATCH) {
      const id = next;
      next = id === PREKEY_LAST_ID ? 1 : id + 1;
      if (Object.hasOwn(s.prekeys, id) || held.has(id)) continue;
      const k = Signal.PrivateKey.generate();
      await this.prekeys.savePreKey(id, Signal.PreKeyRecord.new(id, k.getPublicKey(), k));
      at[id] = { made };
      out.push({ id, pub: b64(k.getPublicKey().serialize()) });
    }
    s.nextPreKey = next;
    return out;
  }

  // ── Talking to our own server ──

  url(path) { return `https://${this.me.server}${path}`; }

  async signIn() {
    const me = this.me;
    // What this computer holds. Joining again may set it aside while the
    // server answers: the answer is then for what was set aside, and changes
    // nothing in what came after it.
    const d = this.vault.data;
    const ch = await this.net.request('POST', this.url('/api/v1/session/challenge'), { body: { address: me.address, device: me.device }, dated: this.#heard });
    const key = crypto.createPrivateKey({ key: unb64(me.auth), format: 'der', type: 'pkcs8' });
    const sig = sign(key, ContextSession, me.domain, me.address, String(me.device), ch.nonce);
    let res;
    try {
      res = await this.net.request('POST', this.url('/api/v1/session'), { body: { address: me.address, device: me.device, nonce: ch.nonce, sig }, app: this.appVersion, dated: this.#heard });
    } catch (e) {
      if (this.vault.data !== d) throw e;
      // The server says this device was removed only once the device proved
      // its key. The app stops for good; the conversations stay readable.
      if (e instanceof HttpError && e.status === 410) {
        // The organization may have chosen that this app deletes what it
        // holds. Removed by another of the person's computers, which may be
        // a stolen one, it hides the conversations first (S14).
        const held = e.body.erase === true ? heldOf(e.body.held) : null;
        if (e.body.erase === true) this.#erase(held ? held.days : 0);
        this.vault.data.removed = { text: held ? held.text : e.message, at: this.clock() };
        this.#onlyMessages();
        this.running = false;
        if (e.body.erase === true) await this.#saveErased(held);
        else await this.vault.save();
        this.changed();
        await this.#sweepSent();
      }
      if (e instanceof HttpError && e.status === 426 && this.outdated !== e.message) {
        this.outdated = e.message;
        this.changed();
      }
      // The server does not know this computer at all: put back from a copy
      // made before it joined. Nothing is proved by that, so the app only
      // says it and offers to join again; it keeps asking, as a later copy
      // may know it again.
      if (e instanceof HttpError && e.status === 401 && e.body.code === 'unknown') {
        if (!d.unknown || d.unknown.text !== e.message) {
          d.unknown = { text: e.message, at: this.clock() };
          await this.vault.save();
          this.changed();
        }
      }
      throw e;
    }
    if (this.vault.data !== d) throw new Error('This app is joining again.');
    this.token = res.token;
    if (d.unknown) {
      delete d.unknown;
      delete d.again;
      await this.vault.save();
      this.changed();
    }
    if (this.outdated) {
      this.outdated = '';
      this.changed();
    }
  }

  async api(method, path, opts = {}) {
    // A removed app asks its server nothing more.
    if (this.vault.data.removed) throw new Error(this.vault.data.removed.text);
    if (!this.token) await this.signIn();
    const ask = () => this.net.request(method, this.url(path), { ...opts, token: this.token, dated: this.#heard });
    try {
      return await ask();
    } catch (e) {
      if (!(e instanceof HttpError) || e.status !== 401) throw e;
      this.token = null;
      await this.signIn();
      return ask();
    }
  }

  // ── Trust ──

  // orgKey returns the verified key of a domain we may talk to, or null.
  orgKey(domain) {
    if (domain === this.me.domain) return this.me.orgKey;
    const o = own(this.vault.data.orgs, domain);
    return o && !o.blocked ? o.key : null;
  }

  // #unconfirmed holds each partner our server lists with a key this app
  // does not take, as the list read last showed: 'down' when DNS did not
  // answer, 'record' when the partner's DNS record does not give that key;
  // and the name it is listed by.
  #unconfirmed = new Map();

  // #notConfirmed says whether a partner is listed with a key this app has
  // not confirmed: one it never saw, or a new key that kept the old one.
  #notConfirmed(domain) {
    const o = own(this.vault.data.orgs, domain);
    return this.#unconfirmed.has(domain) || Boolean(o && o.blocked);
  }

  // #heldPartners is what the window says of each partner whose key is not
  // confirmed: none of its people is listed, so without a word of it they
  // are just gone from the list (C63). seen tells one with a new key from
  // one this app never held a key for. The vault remembers the first; the
  // others are known once a list is read.
  #heldPartners() {
    const { orgs, removed } = this.vault.data;
    if (removed) return [];
    const held = new Map();
    const name = (n, domain) => (typeof n === 'string' && n ? n : domain);
    for (const [domain, o] of Object.entries(orgs)) {
      if (o && o.blocked && !o.off) held.set(domain, { domain, name: name(o.name, domain), why: o.unconfirmed === 'down' ? 'down' : 'record', seen: true });
    }
    for (const [domain, u] of this.#unconfirmed) {
      if (!held.has(domain)) held.set(domain, { domain, name: name(u.name, domain), why: u.why, seen: false });
    }
    return [...held.values()];
  }

  // #off says whether the list read last leaves a partner out. What waited
  // for its new key to be confirmed waits for nothing then: no list that
  // could confirm it names it (F14).
  #off(domain) {
    const o = own(this.vault.data.orgs, domain);
    return Boolean(o && o.off);
  }

  // acceptCert pins a device the organization certified, as one of the
  // person's set. A number is never given to two devices, so a known number
  // with another key is refused, and so is a number that comes back with
  // another key than it had. It reports 'same', 'new' for a person not seen
  // before, 'added' for one more device of someone known, 'back' for one that
  // was no longer listed and is again, 'gone' for a device no longer listed,
  // whose messages from before still open, or 'rejected'. listed is a
  // certificate from the directory.
  acceptCert(cert, listed = false) {
    let domain;
    try { ({ domain } = parseAddress(cert.address)); } catch { return 'rejected'; }
    const key = this.orgKey(domain);
    if (!key || !checkCert(cert, key, domain)) return 'rejected';
    const pins = this.vault.data.pins;
    const pin = own(pins, cert.address);
    const known = own(pin && pin.devices, cert.device);
    if (known) {
      if (known.identityKey !== cert.identityKey) return 'rejected';
      pin.name = cert.name;
      if (listed) delete known.unlisted;
      return 'same';
    }
    // Someone who left keeps the devices they had, for what they sent before;
    // their address is never given to anyone else, so nothing new is taken,
    // but for a device their organization certified before they left: what
    // they sent from it then still opens, within LATE of when they left, and
    // nothing is sent to it (C72).
    if (this.#left(cert.address) && !(Number.isSafeInteger(cert.issued) && cert.issued * 1000 <= this.vault.data.left[cert.address].at)) {
      return 'rejected';
    }
    const back = own(pin && pin.gone, cert.device);
    if (back && back.identityKey !== cert.identityKey) return 'rejected';
    // Only the directory brings a device back.
    if (back && !listed) return 'gone';
    if (pin && Object.keys(pin.devices).length >= MAX_DEVICES) return 'rejected';
    // unlisted is a device known from a message or its keys alone: the
    // directory, perhaps an older copy of a partner's, has not listed it yet.
    const dev = { identityKey: cert.identityKey, issued: cert.issued, ...(listed ? {} : { unlisted: true }) };
    if (!pin) {
      pins[cert.address] = { name: cert.name, devices: { [cert.device]: dev }, gone: {} };
      return 'new';
    }
    pin.name = cert.name;
    pin.devices[cert.device] = dev;
    if (!back) return 'added';
    delete pin.gone[cert.device];
    // One the directory lists for the first time was told of when it was
    // added. A removed one is told of each time it comes back, or whoever
    // runs its organization's server could bring a stolen device back and
    // take it away again without a word (S43).
    return back.unlisted ? 'same' : 'back';
  }

  // #accept takes a certificate as acceptCert does, tells of a device that
  // was added or came back, and reports whether it was not refused.
  #accept(cert, listed = false) {
    const r = this.acceptCert(cert, listed);
    if (r === 'added' || r === 'back') this.#deviceAdded(cert, r === 'back');
    return r !== 'rejected';
  }

  // #deviceAdded tells of a device someone known added: in the conversation
  // with them, or, for this person's own, as a notice on this computer with a
  // way to remove it. A device this computer approved, and those the person
  // had before this computer joined, need no notice. One that was removed and
  // is back does, whoever approved it once: a removed computer deletes its
  // keys and joins again under a new number, so no one brings it back in the
  // ordinary way.
  #deviceAdded(cert, back) {
    const d = this.vault.data;
    if (cert.address === this.me.address) {
      // There is at most one for each device the person has: a notice goes
      // with its device.
      if (!back && (!d.devicesKnown || this.#approved.has(cert.identityKey))) return;
      (d.notices ||= []).push({ id: newId(), kind: 'device-added', device: cert.device, at: this.clock(), ...(back ? { back } : {}) });
      return;
    }
    if (Array.isArray(d.convs[cert.address]) && d.convs[cert.address].length) {
      const by = `It was confirmed by ${parseAddress(cert.address).domain}.`;
      // Told of each time, in one line a day, or a server that brings it back
      // and takes it away again would add lines without end.
      if (back) {
        this.#line(cert.address, `back ${cert.device}`, (n) => `A device that was removed from ${cert.name}'s account is back${n > 1 ? ` (${n} times today)` : ''}. ${by} This is not usual: ask ${cert.name} about it by phone or in person.`);
      } else {
        this.#system(cert.address, `${cert.name} added a device. ${by}`);
      }
    }
  }

  // #dropUnlisted stops sending to the devices of a person that their
  // organization no longer lists, and keeps their numbers, keys and sessions,
  // so what they sent before still opens. This computer itself stays: its
  // server tells it when it was removed.
  #dropUnlisted(address, listed) {
    const d = this.vault.data;
    const pin = own(d.pins, address);
    if (!pin) return;
    pin.gone ||= {};
    for (const id of Object.keys(pin.devices).map(Number)) {
      if (listed.includes(id) || (address === this.me.address && id === this.me.device)) continue;
      const { identityKey, unlisted } = pin.devices[id];
      pin.gone[id] = { identityKey, at: this.clock(), ...(unlisted ? { unlisted } : {}) };
      delete pin.devices[id];
      if (address === this.me.address) d.notices = (d.notices || []).filter((n) => !(n.kind === 'device-added' && n.device === id));
    }
    // Numbers only grow, so the first ones are the oldest; their sessions go
    // with them.
    const gone = Object.keys(pin.gone);
    for (const id of gone.slice(0, Math.max(0, gone.length - MAX_GONE))) {
      delete pin.gone[id];
      delete d.signal.sessions[`${address}.${id}`];
    }
  }

  // #dropUnknown drops the pins of people the list just read does not name
  // and this app holds nothing of: no conversation, block, departure, message
  // waiting to be checked or waiting to go. Those it has a session with stay
  // meanwhile, UNLISTED_MOST of each organization: what they send once they
  // are listed again would not open without it. Past that, those the list
  // left out first go first, their sessions with them (F20). A list that
  // names someone again takes them as new. Without this, a partner naming
  // new people at every read would grow every vault for good (S50). A
  // conversation of notices alone holds nothing anyone wrote, so it goes too:
  // each of those people could leave one, with a message that does not open
  // (F6). The people of a partner whose key is not confirmed are left as they
  // were.
  #dropUnknown() {
    const d = this.vault.data;
    const keep = new Set([this.me.address, ...d.people.map((p) => p.address)]);
    for (const item of d.outbox) if (item && typeof item.to === 'string') keep.add(item.to);
    for (const w of Array.isArray(d.waiting) ? d.waiting : []) if (w && w.env && typeof w.env.from === 'string') keep.add(w.env.from);
    const stays = (address) => {
      if (keep.has(address) || this.#left(address) || this.#blocked(address)) return true;
      let domain;
      try { ({ domain } = parseAddress(address)); } catch { return false; }
      return this.#unconfirmed.has(domain);
    };
    for (const [address, conv] of Object.entries(d.convs)) {
      if (Array.isArray(conv) && conv.every((m) => m && m.dir === 'system') && !stays(address)) delete d.convs[address];
    }
    const sessions = new Map();
    for (const id of Object.keys(d.signal.sessions)) {
      const address = id.slice(0, id.lastIndexOf('.'));
      sessions.set(address, [...(sessions.get(address) || []), id]);
    }
    const only = new Map();
    for (const [address, pin] of Object.entries(d.pins)) {
      if (stays(address) || (Array.isArray(own(d.convs, address)) && d.convs[address].length)) {
        delete pin.missing;
      } else if (sessions.has(address)) {
        pin.missing ||= this.#latest();
        const domain = address.slice(address.indexOf('@') + 1);
        only.set(domain, [...(only.get(domain) || []), address]);
      } else {
        delete d.pins[address];
      }
    }
    for (const list of only.values()) {
      list.sort((a, b) => d.pins[a].missing - d.pins[b].missing);
      for (const address of list.slice(0, Math.max(0, list.length - UNLISTED_MOST))) {
        for (const id of sessions.get(address)) delete d.signal.sessions[id];
        delete d.pins[address];
      }
    }
  }

  // #partnerRebuilt forgets what this app trusted at a partner that set up
  // its server again under a new key: its people's devices, their numbers and
  // the sessions with them, so the devices the new server certifies are taken
  // as new and nothing signed with the old key opens. Conversations stay,
  // each with a notice. What waited to go there was written before the
  // change and is not sent. Who left and who is blocked stay as they were.
  #partnerRebuilt(domain, name) {
    const d = this.vault.data;
    const there = (address) => {
      try { return parseAddress(address).domain === domain; } catch { return false; }
    };
    for (const address of Object.keys(d.pins)) if (there(address)) delete d.pins[address];
    for (const id of Object.keys(d.signal.sessions)) if (there(id.slice(0, id.lastIndexOf('.')))) delete d.signal.sessions[id];
    const why = `${name} set up its server again before this was sent. Send it again if you still want to.`;
    d.outbox = d.outbox.filter((item) => {
      if (!there(item.to)) return true;
      this.#markFailed(item, why);
      return false;
    });
    for (const [address, conv] of Object.entries(d.convs)) {
      if (there(address) && Array.isArray(conv) && conv.length) {
        this.#system(address, `${name} set up its server again with a new key, confirmed by ${domain} and accepted by your organization. Earlier messages stay here.`);
      }
    }
    this.log(`partner ${domain} has a new key: what was trusted under the old one was dropped`);
  }

  #system(address, text) {
    const conv = (this.vault.data.convs[address] ||= []);
    const line = { id: newId(), dir: 'system', kind: 'notice', text, at: this.clock(), received: this.#latest() };
    conv.push(line);
    return line;
  }

  // #line says in the conversation with address what someone else can make
  // happen again and again. Each kind has one line there a day: the next time
  // it goes to the end, and text, given how often it was that day, says so
  // (F6).
  #line(address, kind, text) {
    const { lines } = this.#today();
    const key = `${address} ${kind}`;
    const was = lines.get(key);
    const conv = own(this.vault.data.convs, address);
    const i = was && Array.isArray(conv) ? conv.lastIndexOf(was.line) : -1;
    if (i >= 0) conv.splice(i, 1);
    const n = was ? was.n + 1 : 1;
    lines.set(key, { line: this.#system(address, text(n)), n });
  }

  // #erase deletes what this app holds, as a removed person's organization
  // chose: conversations, contacts and keys. Only who it was stays, to say
  // what happened. With days, what joining again would bring back is held for
  // that long: nothing shows it, and #prune deletes it then. The keys and
  // what waited to go out go at once either way.
  #erase(days = 0) {
    this.#renewKey = true;
    const d = this.vault.data;
    const held = days ? { held: { until: this.#latest() + days * DAY, convs: d.convs, left: d.left, blocked: d.blocked, unblocked: d.unblocked,
      deleted: d.deleted, retention: d.retention, pins: d.pins, orgs: d.orgs } } : {};
    const me = d.me;
    const own = d.orgs[me.domain];
    this.vault.data = {
      v: d.v,
      me: { address: me.address, name: me.name, device: me.device, domain: me.domain, server: me.server, orgKey: me.orgKey, orgName: me.orgName, joined: me.joined },
      signal: { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 },
      pins: {},
      orgs: own ? { [me.domain]: own } : {},
      people: [],
      convs: {},
      outbox: [],
      notices: [],
      time: d.time,
      ...held,
    };
  }

  // #prune deletes messages older than the organization lets its apps keep
  // them, and what is held, once its days are over. It looks into what is set
  // aside to join again too. It reports whether anything went.
  //
  // What is held goes once either clock says its days are over: deleting is
  // what the organization chose for it, and a clock put back stretches
  // nothing.
  #prune() {
    let gone = false;
    const late = this.#latest();
    for (const at of this.#parts()) {
      if (!at.held || late < at.held.until) continue;
      delete at.held;
      this.#renewKey = true;
      gone = true;
    }
    const now = this.#earliest();
    for (const at of this.#parts()) {
      if (this.#pruneOld(at, now)) gone = true;
      // What was deleted longer ago comes no more.
      const last = Array.isArray(at.deleted) ? at.deleted.filter((g) => now - g.at <= LATE) : [];
      if (!at.deleted || last.length === at.deleted.length) continue;
      if (last.length) at.deleted = last; else delete at.deleted;
      gone = true;
    }
    return gone;
  }

  // #pruneOld deletes the messages in d that are older than its retention, by
  // when they reached this computer, with anything still waiting to go out.
  #pruneOld(d, now) {
    if (!RETENTION_DAYS.includes(d.retention) || d.retention === 0) return false;
    const cutoff = now - d.retention * DAY;
    let gone = false;
    for (const [address, conv] of Object.entries(d.convs)) {
      const kept = conv.filter((m) => had(m) >= cutoff);
      if (kept.length === conv.length) continue;
      gone = true;
      if (kept.length) d.convs[address] = kept; else delete d.convs[address];
    }
    // What waits goes with its message; a receipt has none, only its time.
    // A block passed on is no message and stays, and so does a list of them,
    // which has no time, and the word that a message was deleted: a computer
    // that was off may get that message only now.
    const waits = ({ to, payload }) => ['block', 'delete'].includes(payload.kind) || (d.convs[to] || []).some((m) => m.dir === 'out' && m.id === payload.id)
      || typeof payload.at !== 'number' || payload.at >= cutoff;
    const outbox = (d.outbox || []).filter(waits);
    if (d.outbox && outbox.length !== d.outbox.length) { d.outbox = outbox; gone = true; }
    return gone;
  }

  // #tidy prunes and saves, if anything went.
  async #tidy() {
    await this.serial(async () => {
      const ticked = this.#tick();
      const changed = [this.#noFuture(), this.#prune()].some(Boolean);
      if (ticked || changed) await this.#saveVault();
      if (changed) this.changed();
      await this.#sweepSent();
    });
  }

  // ── Copies of sent files ──
  //
  // The sender's app keeps the sealed copy of each file it sends, next to the
  // vault, so the file can be saved again from the conversation. A copy is
  // useless without the file's key, which only the vault holds, and it is
  // deleted with its message, or after FILE_DAYS.

  #sending = new Set();

  #sentDir() {
    return typeof this.vault.file === 'string' ? path.join(path.dirname(this.vault.file), 'sent') : null;
  }

  #sentPath(id) {
    const dir = this.#sentDir();
    return dir && typeof id === 'string' && ID.test(id) ? path.join(dir, id) : null;
  }

  // #keepSent writes a copy and reports whether it was kept. A file goes
  // even if its copy could not be written.
  async #keepSent(id, sealed) {
    const file = this.#sentPath(id);
    if (!file) return false;
    const tmp = file + '.' + crypto.randomBytes(6).toString('hex') + '.tmp';
    try {
      await fs.mkdir(path.dirname(file), { recursive: true });
      await fs.writeFile(tmp, sealed, { mode: 0o600, flag: 'wx' });
      await fs.rename(tmp, file);
      return true;
    } catch (e) {
      await fs.rm(tmp, { force: true }).catch(() => {});
      this.log('a sent file is not kept on this computer: ' + e.message);
      return false;
    }
  }

  // #saveable says whether a file message can still be saved.
  #saveable(m, now = this.#earliest()) {
    if (m.kind !== 'file' || !m.file) return false;
    if (m.dir === 'out' && !m.file.local && !m.file.copy) return false;
    return had(m) >= now - FILE_DAYS * DAY;
  }

  // #sweepSent deletes every copy whose message is gone or too old, and
  // anything else left in the folder.
  async #sweepSent() {
    const dir = this.#sentDir();
    if (!dir) return;
    let names;
    try { names = await fs.readdir(dir); } catch { return; }
    const keep = new Set();
    // Conversations set aside to join again keep their copies too.
    const now = this.#earliest();
    for (const { convs } of this.#parts()) {
      for (const conv of Object.values(convs || {})) {
        for (const m of conv) if (m.dir === 'out' && this.#saveable(m, now)) keep.add(m.id);
      }
    }
    for (const n of names) {
      if (keep.has(n) || [...this.#sending].some((id) => n.startsWith(id))) continue;
      await fs.rm(path.join(dir, n), { force: true, recursive: true }).catch((e) => this.log('a sent file stays for now: ' + e.message));
    }
  }

  #left(address) {
    const l = this.vault.data.left;
    return Boolean(l && Object.hasOwn(l, address));
  }

  #orgName(domain) {
    const o = own(this.vault.data.orgs, domain);
    return domain === this.me.domain ? this.me.orgName : o ? o.name : domain;
  }

  // #acceptDeparture records that someone this app knew left, when their
  // own organization signed it. Their conversation stays, closed, with a
  // notice; what was waiting to go to them is not sent.
  #acceptDeparture(dep) {
    let domain;
    try { ({ domain } = parseAddress(dep && dep.address)); } catch { return false; }
    const d = this.vault.data;
    if (dep.address === this.me.address || this.#left(dep.address)) return false;
    if (!Object.hasOwn(d.convs, dep.address) && !Object.hasOwn(d.pins, dep.address)) return false;
    const key = this.orgKey(domain);
    if (!key || !checkDeparture(dep, key, domain)) return false;
    (d.left ||= {})[dep.address] = { name: dep.name, at: dep.left * 1000 };
    d.outbox = d.outbox.filter((item) => {
      if (item.to !== dep.address) return true;
      this.#markFailed(item);
      return false;
    });
    // A notice only where there is a conversation, which stays listed to be
    // read; otherwise the person simply leaves the list.
    if (Array.isArray(d.convs[dep.address])) {
      this.#system(dep.address, `${dep.name} left ${this.#orgName(domain)} on ${day(dep.left * 1000)}. It was confirmed by ${domain}.`);
    }
    return true;
  }

  #canWrite(address) {
    if (!this.joined) throw new Error('This app is joining again.');
    if (this.vault.data.removed) throw new Error(this.vault.data.removed.text);
    if (address === this.me.address) throw new Error('That is you.');
    if (this.#blocked(address)) throw new Error('You blocked this person. Unblock them to write.');
    if (this.#left(address)) {
      const l = this.vault.data.left[address];
      throw new Error(`${l.name} left ${this.#orgName(parseAddress(address).domain)} on ${day(l.at)}. You can still read your conversation.`);
    }
    // Nothing is written to a partner whose key this computer has not
    // confirmed with its DNS record.
    let domain = null;
    try { ({ domain } = parseAddress(address)); } catch { /* refused further on */ }
    if (domain && domain !== this.me.domain && this.#notConfirmed(domain) && !this.#off(domain)) {
      throw new Error(`${this.#orgName(domain)}'s key is not confirmed by its DNS record yet, so nothing can be sent there now.`);
    }
  }

  // syncContacts reads the directory from our server. A partner key it
  // reports that this app does not hold is checked against the partner's own
  // DNS record, so our own server cannot quietly swap one. The list is read
  // and checked outside the serial queue, so a slow server or DNS holds up no
  // message, and applied inside it; what waits for its sender to be checked
  // is opened then. It must not be called from inside the queue, which uses
  // #syncNow.
  async syncContacts(fresh = false) {
    const read = await this.#readContacts(fresh);
    await this.serial(async () => {
      await this.#applyContacts(read);
      await this.#openWaiting();
    });
  }

  // #syncNow reads and applies the list from inside the serial queue.
  async #syncNow(fresh) {
    await this.#applyContacts(await this.#readContacts(fresh));
  }

  // Each read is numbered as it starts; one that started before the read
  // applied last is not applied, so an older list never undoes a newer one.
  #contactsAsked = 0;
  #contactsApplied = 0;

  async #readContacts(fresh) {
    const n = ++this.#contactsAsked;
    const res = await this.api('GET', '/api/v1/contacts' + (fresh ? '?fresh=1' : ''));
    return { n, res, dns: await this.#partnerKeys(this.#partnersIn(res).filter((o) => !this.#trusted(o))) };
  }

  // Engine.DNS_WAIT is how long a read waits for partners' DNS records, all
  // looked up at once. Tests shorten it.
  static DNS_WAIT = 5000;

  // #partnersIn returns the partners in a list our server gave: each named
  // once, by a domain that reads as one and is not this organization's, with
  // a key.
  #partnersIn(res) {
    const seen = new Set();
    return (Array.isArray(res && res.orgs) ? res.orgs : []).filter((o) => o && typeof o === 'object' && domainOK(o.domain)
      && o.domain !== this.me.domain && typeof o.key === 'string' && !seen.has(o.domain) && seen.add(o.domain));
  }

  // #trusted says whether a partner in our server's list comes with the key
  // this app holds and trusts for it. That key needs no DNS lookup: a DNS
  // answer can neither block nor change it, so whoever answers this
  // computer's DNS loses no message for it (S42).
  #trusted(o) {
    const known = own(this.vault.data.orgs, o.domain);
    return Boolean(known && !known.blocked && known.key === o.key);
  }

  // #dns is, for each partner looked up, what its DNS record last gave and
  // until when that is kept, or the lookup that runs.
  #dns = new Map();

  // #lookupKey reads a partner's DNS record as servers do: { key } it gives,
  // or { why } it gives none: 'none', 'many', 'bad' or 'down'.
  #lookupKey(domain) {
    return this.net.txt('_mohur.' + domain).then((records) => {
      try {
        return { key: readTXT(records, domain).key };
      } catch (e) {
        return { why: e instanceof TXTError ? e.why : 'bad' };
      }
    }, (e) => ({ why: dnsWhy(e) }));
  }

  // #partnerKeys looks up, all at once, the DNS record of each of orgs, the
  // partners whose key in the list this app does not trust, and returns what
  // each gave within Engine.DNS_WAIT. A key one gave is kept for a while for
  // a read that comes later; anything else is looked up again at every read.
  // A lookup still running is not started again, and one that answers late
  // gives the next read its answer.
  async #partnerKeys(orgs) {
    const now = this.ticks();
    const results = new Map();
    const waits = [];
    for (const o of orgs) {
      let e = this.#dns.get(o.domain);
      if (e && !e.running && e.until > now && e.result.key === o.key) {
        results.set(o.domain, e.result);
        continue;
      }
      if (!e || !e.running) {
        const running = this.#lookupKey(o.domain).then((result) => {
          this.#dns.set(o.domain, { result, until: result.key ? this.ticks() + DNS_KEEP : 0, running: null });
          return result;
        });
        e = { running };
        this.#dns.set(o.domain, e);
      }
      waits.push(e.running.then((result) => results.set(o.domain, result)));
    }
    if (waits.length) {
      let timer;
      await Promise.race([Promise.all(waits), new Promise((r) => { timer = setTimeout(r, Engine.DNS_WAIT); timer.unref?.(); })]);
      clearTimeout(timer);
    }
    return new Map(results);
  }

  async #applyContacts({ n, res, dns }) {
    if (n < this.#contactsApplied) return;
    this.#contactsApplied = n;
    const d = this.vault.data;
    const mine = Array.isArray(res.orgs) && res.orgs.find((o) => o && o.domain === this.me.domain);
    if (mine && mine.key !== this.me.orgKey) throw new KeyChanged('Your organization\'s key changed. Ask your admin.');
    const was = this.#unconfirmed;
    this.#unconfirmed = new Map();
    for (const o of this.#partnersIn(res)) {
      const known = own(d.orgs, o.domain);
      if (this.#trusted(o)) {
        d.orgs[o.domain] = { name: o.name, key: o.key, blocked: false };
        continue;
      }
      // A key this app does not hold is taken only when the partner's DNS
      // record, as this computer reads it, gives the same (S34, S44). If this
      // app held another, the partner set up its server again: what it
      // trusted under the old key goes before its people are read.
      const r = dns.get(o.domain) || { why: 'down' };
      if (r.key === o.key) {
        if (known && known.key !== o.key) this.#partnerRebuilt(o.domain, o.name);
        d.orgs[o.domain] = { name: o.name, key: o.key, blocked: false };
        continue;
      }
      // Otherwise nothing changes: a partner never seen is not taken, and one
      // with a new key keeps the old one and is held. Neither is written to;
      // what its people send waits until the key is confirmed, and its people
      // are left as they were.
      const why = r.key || r.why !== 'down' ? 'record' : 'down';
      this.#unconfirmed.set(o.domain, { why, name: o.name });
      if (known) d.orgs[o.domain] = { name: o.name, key: known.key, blocked: true, unconfirmed: why };
      if (was.get(o.domain)?.why !== why) {
        this.log(`partner ${o.domain}: its ${known ? 'new ' : ''}key is not taken, as ${why === 'down' ? 'DNS did not answer' : 'its DNS record does not give it'}`);
      }
    }
    // A partner the list leaves out is not connected with this person's
    // organization now, or does not let this person write to it: the
    // conversations with its people say so, until it is listed again.
    const named = new Set((Array.isArray(res.orgs) ? res.orgs : []).map((o) => o && o.domain));
    for (const [domain, o] of Object.entries(d.orgs)) if (!named.has(domain) && o && typeof o === 'object') o.off = true;
    // Each person comes with every device they have, this person too: devices
    // no longer listed are dropped first, then each listed one is pinned.
    const people = [];
    for (const p of Array.isArray(res.people) ? res.people : []) {
      if (!p || this.#left(p.address)) continue;
      // The people of a partner whose key is not confirmed are left as they
      // were: a list from a server whose key for them this app does not take
      // neither drops nor adds a device there.
      let domain;
      try { ({ domain } = parseAddress(p.address)); } catch { continue; }
      if (this.#unconfirmed.has(domain)) continue;
      const certs = Array.isArray(p.devices) ? p.devices.slice(0, MAX_DEVICES) : [];
      if (!certs.length || !certs.every((c) => c && c.address === p.address && Number.isInteger(c.device))) continue;
      this.#dropUnlisted(p.address, certs.map((c) => c.device));
      const pinned = certs.map((c) => this.#accept(c, true)).some(Boolean);
      if (p.address === this.me.address || !pinned) continue;
      people.push({ address: p.address, name: p.name, domain });
    }
    const before = new Set(d.people.map((p) => p.address));
    d.people = people;
    // What waited for someone to be listed again goes now.
    if (people.some((p) => !before.has(p.address) && d.outbox.some((i) => i.to === p.address))) {
      this.#retryAt = 0;
      this.#wake();
    }
    // What this list still leaves out of it is asked about again.
    this.#unlisted.clear();
    // From now on, a device this person adds is told of here.
    d.devicesKnown = true;
    for (const dep of Array.isArray(res.left) ? res.left.slice(0, 2000) : []) this.#acceptDeparture(dep);
    this.#dropUnknown();
    // The organization's choice of how long to keep messages applies at once.
    if (RETENTION_DAYS.includes(res.retention)) d.retention = res.retention;
    this.#noFuture();
    const pruned = this.#prune();
    // The server's directory version as of this list; a newer one in the
    // mail means people or partners changed, and the list is read again.
    this.directory = res.directory;
    this.directoryChanged = false;
    this.syncedAt = this.ticks();
    await this.vault.save();
    this.changed();
    if (pruned) await this.#sweepSent();
  }

  // refreshIfStale reads the contacts again when they are older than maxAge.
  // The window calls it whenever it comes to the front, so a change that was
  // somehow missed shows up without anyone asking.
  refreshIfStale(maxAge = 15000) {
    if (!this.joined || this.ticks() - this.syncedAt < maxAge) return Promise.resolve(false);
    return this.syncContacts().then(() => true);
  }

  // ── Blocking and reporting ──

  //
  // Who is blocked is the person's choice on all their devices, so each
  // change goes to their other ones with its time, and the latest change for
  // each person wins, wherever it was made (C71). A change made here is
  // later than the last one this app knows of, by a millisecond at least: a
  // computer whose clock was ahead decides nothing for good, as the next
  // change made anywhere after it is heard of comes after it. A change made
  // here is dated by the earlier of the two clocks (#earliest), and one passed
  // on that is more than a day later than both clocks here is taken as that
  // day, so no time, a stolen device's neither, can make a block stay for
  // ever. Two changes at the same moment leave the person blocked.

  #blocked(address) {
    const b = this.vault.data.blocked;
    return Boolean(b && Object.hasOwn(b, address));
  }

  // #blockedAt is when blocking address last changed, as far as this app
  // knows: 0 for someone never blocked.
  #blockedAt(address) {
    const d = this.vault.data;
    const t = (v) => (Number.isSafeInteger(v) && v > 0 ? v : 0);
    return Math.max(t(own(d.blocked, address)), t(own(d.unblocked, address)));
  }

  // #setBlock takes a change of blocking address made at, if it is not older
  // than the last one here, and reports whether anything changed. Nothing
  // goes to someone blocked, not even a receipt for what came before, so
  // what waits for them is taken out of the outbox (C36).
  #setBlock(address, on, at) {
    const d = this.vault.data;
    const last = this.#blockedAt(address);
    if (at < last || (at === last && this.#blocked(address))) return false;
    const [to, from] = on ? ['blocked', 'unblocked'] : ['unblocked', 'blocked'];
    (d[to] ||= {})[address] = at;
    if (d[from]) delete d[from][address];
    if (on) this.#notSentTo(address, BLOCKED_BEFORE);
    return true;
  }

  // #takeBlock takes a change of a block that another of this person's
  // devices passed on, {to, on, at}, and reports whether it reads as one.
  // From a device the person no longer has, which may be a stolen one, a
  // block is taken, as it may have been on its way as the device went, but
  // no unblocking.
  #takeBlock(c, gone) {
    if (!c || typeof c.on !== 'boolean' || !Number.isSafeInteger(c.at) || c.at <= 0) return false;
    if (typeof c.to !== 'string' || c.to === this.me.address) return false;
    try { parseAddress(c.to); } catch { return false; }
    if (c.on || !gone) this.#setBlock(c.to, c.on, Math.min(c.at, this.#latest() + DAY));
    return true;
  }

  // #notSentTo takes what waits for address out of the outbox: receipts go,
  // and messages show as not sent, with why.
  #notSentTo(address, why) {
    const d = this.vault.data;
    d.outbox = d.outbox.filter((item) => {
      if (item.to !== address) return true;
      this.#markFailed(item, why);
      return false;
    });
  }

  // #onlyMessages keeps only messages waiting in the outbox of an app its
  // organization removed: it passes nothing on, and they show as waiting
  // until it joins again (C73).
  #onlyMessages() {
    const d = this.vault.data;
    d.outbox = d.outbox.filter((item) => item.payload && COPIED.has(item.payload.kind));
  }

  #person(address) {
    if (typeof address !== 'string' || address.length > 300) throw new Error('Choose someone from your list.');
    parseAddress(address);
    if (address === this.me.address) throw new Error('That is you.');
  }

  // block stops showing a person's messages on this person's devices. Their
  // messages are still opened, so the conversation keys stay in step, but
  // they are not kept and get no delivery receipt. They are not told.
  block(address) { return this.#block(address, true); }

  unblock(address) { return this.#block(address, false); }

  // #block blocks or unblocks someone here and passes it on. Asked for what
  // is so already, it changes nothing and tells no one.
  #block(address, on) {
    return this.serial(async () => {
      this.#person(address);
      if (this.#blocked(address) === on) return;
      const at = Math.max(this.#dated(), this.#blockedAt(address) + 1);
      this.#setBlock(address, on, at);
      await this.vault.save();
      this.changed();
      await this.#passOn({ v: 1, kind: 'block', id: newId(), to: address, on, at });
    });
  }

  // passBlocks passes the whole list of whom this person blocked and
  // unblocked, with when, to their other devices, whenever the set of them
  // changed since it last did, and once a week by this computer's clock,
  // forward or back. The loop calls it every round. The other devices take
  // only what is not older than what they hold.
  passBlocks() {
    return this.serial(async () => {
      const d = this.vault.data;
      if (!this.joined || d.removed) return;
      const others = this.#devices(this.me.address);
      const told = d.blocksTold;
      if (told && String(told.devices) === String(others) && Math.abs(this.clock() - told.at) < BLOCKS_EVERY) return;
      d.blocksTold = { devices: others, at: this.clock() };
      const list = [];
      for (const [map, on] of [[d.blocked, true], [d.unblocked, false]]) {
        for (const to of Object.keys(map || {})) list.push({ to, on, at: this.#blockedAt(to) });
      }
      const items = others.length ? batches(list.filter((c) => c.at > 0)).map((part) => ({ to: this.me.address, payload: { v: 1, kind: 'blocks', id: newId(), list: part } })) : [];
      d.outbox.push(...items);
      await this.vault.save();
      for (const item of items) await this.#first(item).catch((e) => this.log('blocks not passed on: ' + e.message));
    });
  }

  // #passOn tells this person's other devices what changed here, encrypted
  // like a message. An app its organization removed asks its server nothing,
  // and keeps nothing to pass on later (C73).
  async #passOn(payload) {
    if (this.vault.data.removed) return;
    await this.#sendPayload(this.me.address, payload).catch((e) => this.log('not passed on to your other devices: ' + e.message));
  }

  // report tells this person's own admin about someone, with a reason and
  // the person's own note. No message is sent with it: messages stay
  // encrypted between the two people.
  async report(address, reason, note = '') {
    this.#person(address);
    if (!REPORT_REASONS.includes(reason)) throw new Error('Choose a reason.');
    note = String(note || '').trim();
    if ([...note].length > 1000) throw new Error('The note can be up to 1,000 characters.');
    await this.api('POST', '/api/v1/report', { body: { about: address, reason, note } });
  }

  // ── Deleting ──
  //
  // A person deletes a message for themself: it goes from this computer and,
  // told as of a block, from their others. The other person keeps theirs, and
  // is told nothing. Which message it was is kept a while, as it may still
  // come: again, from a sender that got no answer, or for the first time, on
  // a computer that hears of the deleting first.

  // deleteForMe deletes a message in the conversation with address, one this
  // person sent if mine is set, and reports whether it was there. One that
  // waits to be sent goes no more.
  //
  // It changes what is kept at once, outside the serial queue, as #post does:
  // the step in hand there may wait half a minute for an answer, and what
  // someone wants gone is not to stay in sight for it. The others are told in
  // turn.
  async deleteForMe(address, id, mine) {
    this.#person(address);
    const d = this.vault.data;
    const dir = mine ? 'out' : 'in';
    if (!this.joined || !(own(d.convs, address) || []).some((m) => m.dir === dir && m.id === id)) return false;
    const msg = this.#delete(address, dir, id);
    const item = { to: this.me.address, payload: { v: 1, kind: 'delete', id: newId(), to: address, of: id, mine: dir === 'out', at: this.clock() } };
    // An app its organization removed passes nothing on (C73).
    if (!d.removed) d.outbox.push(item);
    this.changed();
    const saved = this.vault.save();
    this.#saving.set(item, saved);
    const stops = this.#stops;
    this.serial(async () => {
      await saved.catch(() => {});
      if (this.#stops !== stops || !(this.vault.data.outbox || []).includes(item)) return;
      await this.#first(item);
    }).catch((e) => this.log('not passed on to your other devices: ' + e.message));
    try {
      await saved;
    } catch (e) {
      throw new Error(UNDELETED, { cause: e });
    } finally {
      this.#saving.delete(item);
    }
    // The copy of a file this app sent is of no use any more.
    if (dir === 'out' && msg.kind === 'file') await this.#sweepSent();
    return true;
  }

  // #delete takes a message out of the conversation with address, and out of
  // the outbox, and returns it, if it was there. Either way it keeps which one
  // it was.
  #delete(address, dir, id) {
    const d = this.vault.data;
    const conv = own(d.convs, address);
    const i = Array.isArray(conv) ? conv.findIndex((m) => m.dir === dir && m.id === id) : -1;
    if (!this.#wasDeleted(address, dir, id)) {
      d.deleted = [...(Array.isArray(d.deleted) ? d.deleted : []), { with: address, dir, id, at: this.#latest() }].slice(-DELETED_MOST);
    }
    if (i < 0) return null;
    const [msg] = conv.splice(i, 1);
    if (!conv.length) delete d.convs[address];
    // What it took may be the room this computer had none of.
    if (this.#full) this.#countKept();
    if (dir === 'out') d.outbox = d.outbox.filter((item) => item.to !== address || item.payload.id !== id);
    return msg;
  }

  #wasDeleted(address, dir, id) {
    const { deleted } = this.vault.data;
    return Array.isArray(deleted) && deleted.some((g) => g.id === id && g.dir === dir && g.with === address);
  }

  // #takeDelete takes the word of another of this person's devices that they
  // deleted a message, {to, of, mine}, and reports whether it reads as one. A
  // device the person no longer has, which may be a stolen one, deletes
  // nothing.
  #takeDelete(p, gone) {
    if (typeof p.of !== 'string' || !ID.test(p.of) || typeof p.mine !== 'boolean') return false;
    if (!gone) this.#delete(p.to, p.mine ? 'out' : 'in', p.of);
    return true;
  }

  // ── Read and unread ──

  // #see marks the messages from the other side as seen, up to the last one
  // last holds for, and returns the ids of those that were not. Messages are
  // in the order they came, so no clock decides what is unread (C28).
  #see(conv, last = () => true) {
    const upTo = conv.findLastIndex((m) => m.dir === 'in' && last(m));
    const fresh = conv.slice(0, upTo + 1).filter((m) => m.dir === 'in' && !m.seen);
    for (const m of fresh) m.seen = true;
    return fresh.map((m) => m.id);
  }

  // markRead records that a conversation was seen up to its newest message
  // from the other side, and tells the other person's app which messages
  // were seen, and when: never someone blocked or gone, and not from an app
  // its organization removed.
  markRead(address) {
    return this.serial(async () => {
      const d = this.vault.data;
      if (!this.joined || !Object.hasOwn(d.convs, address) || !Array.isArray(d.convs[address])) return false;
      const seen = this.#see(d.convs[address]);
      if (!seen.length) return false;
      await this.vault.save();
      this.changed();
      const at = this.clock();
      if (!d.removed && !this.#blocked(address) && !this.#left(address)) {
        for (const ids of batches(seen)) {
          await this.#sendPayload(address, { v: 1, kind: 'read', id: newId(), ids, at }).catch((e) => this.log('read receipt not sent: ' + e.message));
        }
      }
      // This person's other devices count these messages as read too.
      for (const ids of batches(seen)) await this.#passOn({ v: 1, kind: 'seen', id: newId(), to: address, ids, at });
      return true;
    });
  }

  // ── Sending ──

  // #devices lists the devices a payload for address goes to: every device of
  // the person, or, for this person's own address, every other one.
  #devices(address) {
    const pin = own(this.vault.data.pins, address);
    const ids = pin ? Object.keys(pin.devices).map(Number) : [];
    return address === this.me.address ? ids.filter((id) => id !== this.me.device) : ids;
  }

  // #current says whether there is a session with a device. A session nobody
  // answered is given up after 30 days, so no message names a signed prekey
  // its owner may have deleted; the next one starts afresh.
  #current(address, id) {
    const kept = this.vault.data.signal.sessions[`${address}.${id}`];
    return Boolean(kept) && Signal.SessionRecord.deserialize(unb64(kept)).hasCurrentState(new Date(this.clock()));
  }

  // #ensureSessions starts a session with each device of address that has
  // none, from the keys its server hands out, and returns the devices a
  // payload goes to. A device whose keys do not check out is left out.
  //
  // Keys are asked for by device, only for those without a session, so the
  // server spends no one-time prekey of the others (C31). A person not known
  // yet has every device asked for. A device whose keys did not check out
  // is asked for again only after a while.
  async #ensureSessions(address) {
    const self = address === this.me.address;
    const { domain } = parseAddress(address);
    if (!this.orgKey(domain)) {
      // What waits to go to a partner whose new key is not confirmed waits
      // on: a key confirmed later means it set up its server again, and
      // what was written before is not sent then.
      if (this.#notConfirmed(domain) && !this.#off(domain)) throw new Unverified(`${this.#orgName(domain)}'s key is not confirmed yet. Your message waits until it is.`);
      throw new Error('Your organization is not connected with ' + domain + '.');
    }
    const ids = this.#devices(address);
    // This person's other devices are known from the directory; with none,
    // a message has no copies to make.
    if (self && !ids.length) return [];
    const missing = ids.filter((id) => !this.#current(address, id));
    if (ids.length && !missing.length) return ids;
    const now = this.ticks();
    const asked = missing.filter((id) => !(this.#keysAgain.get(`${address}.${id}`)?.at > now));
    if (!ids.length || asked.length) await this.#askKeys(address, ids.length ? asked : null, now);
    const ready = this.#devices(address).filter((id) => this.#current(address, id));
    if (!ready.length && !self) throw new Unverified('That person\'s device could not be verified. Mohur will try again.');
    return ready;
  }

  // #askKeys starts sessions from the keys address's server hands out for
  // the devices named, or for all with named null, and notes how each went.
  async #askKeys(address, named, now) {
    const res = await this.api('GET', '/api/v1/keys?address=' + encodeURIComponent(address) + (named || []).map((id) => '&device=' + id).join(''));
    for (const b of Array.isArray(res.bundles) ? res.bundles.slice(0, MAX_DEVICES) : []) {
      if (!b || !b.cert || b.cert.address !== address || !this.#accept(b.cert)) continue;
      // This computer is in its own set, and needs no session with itself.
      if (this.#current(address, b.cert.device) || !this.#devices(address).includes(b.cert.device)) continue;
      try {
        const bundle = Signal.PreKeyBundle.new(b.registrationId, b.cert.device,
          b.preKey ? b.preKey.id : null, b.preKey ? Signal.PublicKey.deserialize(unb64(b.preKey.pub)) : null,
          b.signedPreKey.id, Signal.PublicKey.deserialize(unb64(b.signedPreKey.pub)), unb64(b.signedPreKey.sig),
          Signal.PublicKey.deserialize(unb64(b.cert.identityKey)),
          b.kyberPreKey.id, Signal.KEMPublicKey.deserialize(unb64(b.kyberPreKey.pub)), unb64(b.kyberPreKey.sig));
        await Signal.processPreKeyBundle(bundle, Signal.ProtocolAddress.new(address, b.cert.device), this.#self(), this.sessions, this.identity,
          new Date(this.clock()));
      } catch (e) {
        this.log(`a device of ${address} has keys that do not check out: ${e.message}`);
      }
    }
    // A device still without a session, its keys refused or not handed out,
    // waits twice as long as the last time before it is asked for again.
    for (const id of named || this.#devices(address)) {
      const key = `${address}.${id}`;
      if (this.#current(address, id)) {
        this.#keysAgain.delete(key);
        continue;
      }
      const last = this.#keysAgain.get(key);
      const wait = last ? Math.min(KEYS_AGAIN_MOST, last.wait * 2) : KEYS_AGAIN_FIRST;
      this.#keysAgain.set(key, { wait, at: now + wait });
    }
  }

  // When each device whose keys did not check out may be asked for again, by
  // address and device, while the app runs.
  #keysAgain = new Map();

  #self() { return Signal.ProtocolAddress.new(this.me.address, this.me.device); }

  // #listedNow throws for a message to someone the list read last does not
  // name, as a person between devices after New device: the devices this app
  // still holds for them are gone, and a message to those would be lost and
  // show as sent (F12). It waits until they are listed again. At a partner
  // the list leaves out, our server says why no one there can be written to;
  // and before any list was read, nothing is known.
  #listedNow(item) {
    const d = this.vault.data;
    if (item.to === this.me.address || !COPIED.has(item.payload.kind) || !d.devicesKnown) return;
    const { domain } = parseAddress(item.to);
    if (!this.orgKey(domain) || this.#off(domain) || d.people.some((p) => p.address === item.to)) return;
    const pin = own(d.pins, item.to);
    throw new Unverified(`${pin && typeof pin.name === 'string' ? pin.name : item.to} is not on your list now. Your message waits until they are listed again.`);
  }

  async #encryptFor(address, id, payload) {
    const ct = await Signal.signalEncrypt(pad(Buffer.from(JSON.stringify(payload))), Signal.ProtocolAddress.new(address, id), this.#self(), this.sessions,
      this.identity, new Date(this.clock()));
    return { to: address, toDevice: id, type: ct.type(), body: b64(ct.serialize()) };
  }

  // #deliver encrypts one payload for every device that gets it and sends
  // them in one request: each of the recipient's devices, and, for a message,
  // a copy for each of the sender's other devices, which shows it as sent
  // there. A payload for this person's own address goes to their other
  // devices only. When the recipient's devices changed since the app last
  // read them, it reads them again and tries once more.
  //
  // The request says whose devices the message must all reach, and which of
  // them this app leaves out, so the server refuses one that leaves out a
  // device this app has not heard of (C30). A server of version 0.2.0 does
  // not look at it.
  //
  // It returns whether anything was sent: a payload for this person's other
  // devices goes nowhere while they have none.
  async #deliver(item, again = true) {
    this.#listedNow(item);
    const envs = [];
    const asks = new URLSearchParams();
    const encrypt = async (who, address, payload) => {
      const ready = await this.#ensureSessions(address);
      for (const id of ready) envs.push(await this.#encryptFor(address, id, payload));
      asks.append('every', who);
      const out = this.#devices(address).filter((id) => !ready.includes(id));
      for (const id of new Set([...out, ...(this.#unlisted.get(address) || [])])) asks.append('without', `${who}.${id}`);
    };
    const self = item.to === this.me.address;
    await encrypt(self ? 'own' : 'to', item.to, item.payload);
    if (!self && COPIED.has(item.payload.kind)) await encrypt('own', this.me.address, { ...item.payload, to: item.to });
    if (!envs.length) return false;
    if (item.blobs) for (const env of envs) env.blobs = item.blobs;
    await this.vault.save();
    // Asking for keys may take a while, and the person may have deleted it
    // meanwhile.
    if (!this.vault.data.outbox.includes(item)) throw new TakenOut();
    try {
      await this.api('POST', '/api/v1/send?' + asks, { body: { envelopes: envs } });
    } catch (e) {
      if (!again || !(e instanceof HttpError) || e.status !== 409) throw e;
      await this.#syncNow(true);
      this.#noteUnlisted(item.to, missedIn(e));
      // The list read again may have taken it out, with its reason: it goes
      // nowhere.
      if (!this.vault.data.outbox.includes(item)) throw new TakenOut();
      return this.#deliver(item, false);
    }
    return true;
  }

  // The devices our server said a message leaves out, and which this app does
  // not take even now that it read the directory again, by address, until the
  // next time it reads it. It tells the server that it leaves them out, so
  // one device whose certificate does not check out stops no message.
  #unlisted = new Map();

  #noteUnlisted(to, missed) {
    if (!missed) return;
    const of = { own: this.me.address, ...(to === this.me.address ? {} : { to }) };
    for (const [who, address] of Object.entries(of)) {
      const known = this.#devices(address);
      const ids = (Array.isArray(missed[who]) ? missed[who] : []).slice(0, MAX_DEVICES)
        .filter((id) => Number.isInteger(id) && id > 0 && id <= MAX_DEVICE_ID && !known.includes(id));
      if (ids.length) this.#unlisted.set(address, ids);
    }
  }

  // #sendPayload puts a payload in the outbox, saved before its first try,
  // so one the app was sending when it quit goes when it starts again, and
  // tries it once now.
  async #sendPayload(to, payload) {
    const item = { to, payload };
    this.vault.data.outbox.push(item);
    await this.vault.save();
    return this.#first(item);
  }

  // #first tries an item in the outbox once. Sent, it leaves the outbox and
  // its message is marked sent in the same save. It stays, 'waiting', while
  // the server or the recipient's organization cannot take it yet. Anything
  // else refuses this item alone: it leaves the outbox and the reason is
  // thrown.
  //
  // A message goes behind the older ones that wait for the same person: they
  // are tried first, and while one waits, so does it (F13). A receipt says
  // nothing that an order matters to, and goes by itself.
  async #first(item) {
    let went;
    if (COPIED.has(item.payload.kind)) {
      const { outbox } = this.vault.data;
      const older = outbox.slice(0, outbox.indexOf(item)).filter((i) => i.to === item.to);
      const waits = older.length ? await this.#pass(older) : '';
      if (!this.vault.data.outbox.includes(item)) return 'failed';
      if (waits) {
        this.#retryWait = 0;
        this.#tryLater(waits === 'all');
        return 'waiting';
      }
    }
    try {
      went = await this.#deliver(item);
    } catch (e) {
      if (e instanceof TakenOut || this.#waitAll(e) || waitable(e)) {
        // Taken out meanwhile, as when the person left: it waits no more.
        if (!this.vault.data.outbox.includes(item)) return 'failed';
        this.#noteWhy(item.to, e);
        // A new message is tried again soon, however long those before it
        // have waited. A receipt joins the wait there is, so what someone
        // sends does not set how often this app tries.
        if (COPIED.has(item.payload.kind) || this.vault.data.outbox.length === 1) {
          this.#retryWait = 0;
          this.#tryLater(this.#waitAll(e));
        }
        return 'waiting';
      }
      this.#unqueue(item);
      await this.vault.save();
      throw e;
    }
    this.#unqueue(item);
    this.#markSent(item);
    await this.vault.save();
    if (went && this.#opens(item.to)) {
      this.#retryAt = 0;
      this.#wake();
    }
    return 'sent';
  }

  // #opens says whether a message that went to address shows that what waits
  // may go now too: our server takes mail again, or something waits for the
  // same person or the same partner. Mail for anyone else says nothing of
  // them, and what waits for them keeps its pace.
  #opens(address) {
    const at = (a) => a.slice(a.lastIndexOf('@') + 1);
    const domain = at(address);
    return this.#stuck || this.vault.data.outbox.some((i) => i.to === address || (domain !== this.me.domain && at(i.to) === domain));
  }

  // #waitAll says whether a failed try means nothing can go now: the server
  // gave no answer, or does not take this app now (too old, not known, or
  // removed). Everything then waits, and no message is refused for it.
  #waitAll(e) {
    const d = this.vault.data;
    return e instanceof Unreachable || Boolean(this.outdated || d.unknown || d.removed);
  }

  // #unqueue takes an item out of the outbox as it is now. A departure or the
  // retention may have taken it out already.
  #unqueue(item) {
    const box = this.vault.data.outbox;
    const i = box.indexOf(item);
    if (i >= 0) box.splice(i, 1);
  }

  // #settle records how a send ended. A refusal (such as an admin's choice
  // that this person may not write there) leaves the message as not sent,
  // not as sending forever, and the window shows the reason. One a receipt
  // showed arrived meanwhile stays so.
  async #settle(msg, sending) {
    try {
      const status = await sending;
      if (!arrived(msg)) msg.status = status;
    } catch (e) {
      if (arrived(msg)) return;
      msg.status = 'failed';
      msg.reason = reasonOf(e);
      throw new NotSent(msg.reason, { cause: e });
    } finally {
      await this.vault.save();
      this.changed();
    }
  }

  // #saving holds the messages on their way into the vault for the first
  // time, each with its save.
  #saving = new Map();

  // #post puts a message in its conversation and in the outbox, and saves
  // both at once, outside the serial queue: the step in hand there may wait
  // half a minute for an answer, and until then the message would be shown
  // nowhere, and lost with the window closed (F5). Only its first try waits
  // for its turn, unless a pass over the outbox came to it before.
  //
  // One this computer cannot save is taken back, and nothing was sent of it:
  // no pass touches a message that is not saved yet.
  async #post(to, msg, payload, blobs) {
    const d = this.vault.data;
    const item = { to, payload, blobs };
    this.#store(to, msg);
    d.outbox.push(item);
    this.changed();
    const saved = this.vault.save();
    this.#saving.set(item, saved);
    // In the queue from the start, so an app that quits waits for it.
    const stops = this.#stops;
    const turn = this.serial(() => saved.then(() => this.#turn(item, msg, stops), () => {}));
    turn.catch(() => {});
    try {
      await saved;
    } catch (e) {
      d.outbox = d.outbox.filter((i) => i !== item);
      if (Array.isArray(d.convs[to])) d.convs[to] = d.convs[to].filter((m) => m !== msg);
      this.changed();
      throw new Error(UNSAVED, { cause: e });
    } finally {
      this.#saving.delete(item);
    }
    await turn;
    return msg.id;
  }

  // #turn is the first try of a message #post saved. One that is no longer
  // in the outbox was sent by a pass meanwhile, or refused then, or taken
  // out, as when the person left. One that was in the queue as the app
  // stopped, as stops shows, goes when it starts again.
  async #turn(item, msg, stops) {
    if (this.#stops !== stops) return;
    const { outbox } = this.vault.data;
    if (Array.isArray(outbox) && outbox.includes(item)) await this.#settle(msg, this.#first(item));
    else if (msg.status === 'failed') throw new NotSent(msg.reason || NOT_SENT);
  }

  async sendText(to, text) {
    this.#canWrite(to);
    text = String(text || '').trim();
    if (!text || text.length > 20000) throw new Error('Messages can be up to 20,000 characters.');
    const msg = { id: newId(), dir: 'out', kind: 'text', text, at: this.clock(), received: this.#latest(), status: 'sending' };
    return this.#post(to, msg, { v: 1, kind: 'text', id: msg.id, text, at: msg.at });
  }

  // sendFile seals a file and uploads it, which may take minutes, outside the
  // serial queue, so mail comes and goes meanwhile; then it checks again that
  // this person can be written to, and the message goes as a text does.
  async sendFile(to, { name, type, data }) {
    this.#canWrite(to);
    if (!Buffer.isBuffer(data) || data.length > MAX_FILE) throw new Error('Files can be up to 100 MB.');
    const d = this.vault.data;
    const key = crypto.randomBytes(32);
    const iv = crypto.randomBytes(12);
    const c = crypto.createCipheriv('aes-256-gcm', key, iv);
    c.setAAD(FILE_AAD);
    const sealed = Buffer.concat([c.update(data), c.final(), c.getAuthTag()]);
    const sha256 = b64(crypto.createHash('sha256').update(sealed).digest());
    const { id: blob } = await this.api('POST', '/api/v1/blobs?to=' + encodeURIComponent(to), { body: sealed, timeout: 10 * 60000 });
    if (typeof blob !== 'string' || !ID.test(blob)) throw new Error('Your server did not take the file.');
    const file = { blob, name: cutName(String(name), MAX_NAME), type: String(type || 'application/octet-stream').slice(0, 127), size: data.length, key: b64(key), iv: b64(iv), sha256 };
    const id = newId();
    this.#sending.add(id);
    try {
      // Whether a copy was kept is this app's own business; the payload
      // below carries the file without it.
      const local = await this.#keepSent(id, sealed);
      // Meanwhile this app may have set its conversations aside to join
      // again, or the person may have been blocked or left. A copy kept for
      // nothing goes at the next look.
      if (this.vault.data !== d) throw new Error('This app is joining again.');
      this.#canWrite(to);
      const msg = { id, dir: 'out', kind: 'file', file: { ...file, local }, at: this.clock(), received: this.#latest(), status: 'sending' };
      return await this.#post(to, msg, { v: 1, kind: 'file', id: msg.id, file, at: msg.at }, [blob]);
    } finally {
      this.#sending.delete(id);
    }
  }

  // #shownFile is what the window needs of a file: its clean name, and
  // whether opening it can run a program or change the computer, or Windows
  // would act on it by itself.
  #shownFile(m, now) {
    const name = cleanFileName(m.file.name);
    return { name, size: m.file.size, saveable: this.#saveable(m, now), runs: canRun(name), acts: actsAlone(name) };
  }

  // openFile fetches a file, checks it and returns its bytes: a received one
  // from our server, a sent one from the copy this app kept. It changes
  // nothing this app holds, so it runs outside the serial queue: a download
  // that takes minutes holds up no mail. A message that went meanwhile, as
  // the organization's time ran out or this app set its conversations aside,
  // gives nothing.
  async openFile(address, msgId) {
    const held = this.vault.data;
    const msg = ((held.convs || {})[address] || []).find((m) => m.id === msgId && m.kind === 'file');
    if (!msg) throw new Error('That file is not in this conversation.');
    const f = msg.file;
    if (!this.#saveable(msg)) throw new Error('That file is no longer available.');
    let sealed;
    // A copy another of this person's devices sent comes from their server,
    // like a received file.
    const kept = msg.dir === 'out' && !f.copy;
    if (kept) {
      const file = this.#sentPath(msg.id);
      try { sealed = file && await fs.readFile(file); } catch { sealed = null; }
      if (!sealed) throw new Error('That file is no longer available.');
    } else {
      sealed = await this.api('GET', '/api/v1/blobs/' + encodeURIComponent(f.blob), { raw: true, timeout: 10 * 60000, limit: MAX_FILE + 64 });
    }
    if (this.vault.data !== held || !(held.convs[address] || []).includes(msg)) throw new Error('That file is no longer available.');
    if (b64(crypto.createHash('sha256').update(sealed).digest()) !== f.sha256) {
      throw new Error(kept ? 'The copy of this file was changed and was not opened.' : 'The file was changed on the way and was not opened.');
    }
    const d = crypto.createDecipheriv('aes-256-gcm', unb64(f.key), unb64(f.iv));
    d.setAAD(FILE_AAD);
    d.setAuthTag(sealed.subarray(sealed.length - 16));
    const data = Buffer.concat([d.update(sealed.subarray(0, sealed.length - 16)), d.final()]);
    return { name: cleanFileName(f.name), type: f.type, data };
  }

  // #retryAt is when what waits in the outbox is tried next, and #retryWait
  // the wait before that. #waker makes that try at its time while the app is
  // connected: the loop itself comes to it only once the server's long poll
  // ends, up to 25 seconds later (C34). #stuck says that nothing could go to
  // anyone at the last try that failed.
  #retryAt = 0;
  #retryWait = 0;
  #stuck = false;
  #waker = null;

  // #tryLater sets the next try, twice as long after this one as the last.
  #tryLater(stuck) {
    this.#stuck = stuck;
    this.#retryWait = Math.min(Math.max(RETRY_FIRST, 2 * this.#retryWait), RETRY_MOST);
    this.#retryAt = this.ticks() + this.#retryWait;
    this.#wake();
  }

  // #wake sets #waker for the next try. Nothing is tried once the app stopped
  // or was removed, nor while the server cannot be reached: the loop sends
  // what waits when it answers again.
  #wake() {
    clearTimeout(this.#waker);
    if (!this.running) return;
    const round = this.#round;
    const live = () => this.running && round === this.#round && this.online && this.joined && !this.vault.data.removed;
    this.#waker = setTimeout(() => {
      if (!live()) return;
      // A timer may end a moment before the time it was set for.
      if (this.ticks() < this.#retryAt) this.#wake();
      else this.flushOutbox(live).catch((e) => this.log('what waits was not sent: ' + e.message));
    }, Math.max(1, Math.ceil(this.#retryAt - this.ticks())));
    this.#waker.unref?.();
  }

  // #why is why messages wait, by the address they are for, as the last try
  // that failed said. Only a message that waits shows it. It is not saved: the
  // next try says it again.
  #why = new Map();

  // #noteWhy keeps why what is for address waits, and reports whether that
  // changed.
  #noteWhy(address, e) {
    const why = waitsFor(e);
    if (why === (this.#why.get(address) || '')) return false;
    if (why) this.#why.set(address, why);
    else this.#why.delete(address);
    return true;
  }

  // flushOutbox sends what waits in the outbox, oldest first, once the wait
  // after the last failed try is over. A message refused, by the server or
  // here, is marked not sent with the reason, and the rest go on. One that
  // cannot go to its person yet, because their organization cannot be reached
  // or must update Mohur, or no device of theirs has keys that check out,
  // keeps the rest for that person waiting behind it, in order, but not those
  // for anyone else. While the server cannot be reached, or takes this app no
  // more for now, everything waits. Its turn in the queue may come once live
  // no longer holds; then it does nothing.
  async flushOutbox(live = () => true) {
    return this.serial(async () => {
      if (!live()) return;
      const { outbox } = this.vault.data;
      if (!outbox.length || this.ticks() < this.#retryAt) return;
      const waits = await this.#pass([...outbox]);
      if (waits) this.#tryLater(waits === 'all');
      else this.#retryWait = 0;
    });
  }

  // #pass tries items of the outbox once each, in the order given, as
  // flushOutbox says. It returns 'all' when nothing can go to anyone now,
  // 'some' when some of them wait, and '' when none does.
  async #pass(items) {
    // The outbox as it is now: reading the contacts again on the way may
    // take items out of it, or put a new one in its place.
    const box = () => this.vault.data.outbox;
    const waits = new Set();
    for (const item of items) {
      // One not saved yet goes at its own turn.
      if (waits.has(item.to) || !box().includes(item) || this.#saving.has(item)) continue;
      try {
        await this.#deliver(item);
      } catch (e) {
        // Taken out on the way, marked with its reason and saved.
        if (e instanceof TakenOut) continue;
        const waitAll = this.#waitAll(e);
        if ((waitAll || waitable(e)) && this.#noteWhy(item.to, e)) this.changed();
        if (waitAll) return 'all';
        if (waitable(e)) {
          waits.add(item.to);
          continue;
        }
        // Refused: this item alone, and the rest go on.
        this.#unqueue(item);
        this.#markFailed(item, reasonOf(e));
        this.log('not sent: ' + e.message);
        await this.vault.save();
        this.changed();
        continue;
      }
      this.#unqueue(item);
      this.#markSent(item);
      await this.vault.save();
      this.changed();
    }
    return waits.size ? 'some' : '';
  }

  #markSent(item) {
    const m = (this.vault.data.convs[item.to] || []).find((x) => x.id === item.payload.id);
    if (m && !arrived(m)) m.status = 'sent';
  }
  // #markFailed shows a message as not sent. One a receipt showed arrived
  // stays so: the answer to its sending was lost on the way back, and the
  // server refused a second try, as a file it freed once it went (C26).
  #markFailed(item, reason) {
    const m = (this.vault.data.convs[item.to] || []).find((x) => x.id === item.payload.id);
    if (!m || arrived(m)) return;
    m.status = 'failed';
    if (reason) m.reason = reason;
  }

  #store(address, msg) {
    const conv = (this.vault.data.convs[address] ||= []);
    if (msg.dir === 'in' && conv.some((m) => m.dir === 'in' && m.id === msg.id)) return false;
    // A copy of a message sent from another of this person's devices is kept once.
    if (msg.dir === 'out' && msg.copy && conv.some((m) => m.dir === 'out' && m.id === msg.id)) return false;
    delete msg.copy;
    conv.push(msg);
    return true;
  }

  // #fileOf is a file as a message describes it, cut to size, or null for
  // one whose blob, key, iv, hash or size do not read as a file's (S37).
  #fileOf(f) {
    const bytes = (s, n) => { try { return typeof s === 'string' && s.length <= 64 && unb64(s).length === n; } catch { return false; } };
    if (!f || typeof f !== 'object' || typeof f.blob !== 'string' || !ID.test(f.blob) || !bytes(f.key, 32) || !bytes(f.iv, 12) || !bytes(f.sha256, 32)
      || !Number.isSafeInteger(f.size) || f.size < 0 || f.size > MAX_FILE) return null;
    return { blob: f.blob, name: cutName(cleanText(String(f.name)), MAX_NAME), type: cleanText(String(f.type)).slice(0, 127), size: f.size, key: f.key, iv: f.iv, sha256: f.sha256 };
  }

  // #fromOwn takes what another of this person's devices passed on, each
  // naming the other person in `to`: a copy of a message it sent there, the
  // messages read there, a message deleted there, or someone blocked or
  // unblocked there; or the whole list of whom it blocked and unblocked, of
  // which it takes each change that reads as one.
  #fromOwn(p, env) {
    const d = this.vault.data;
    const gone = this.#wentAt(env.from, env.fromDevice) !== null;
    if (p.kind === 'blocks' && Array.isArray(p.list)) {
      for (const c of p.list.slice(0, MAX_IDS)) this.#takeBlock(c, gone);
      return;
    }
    try { parseAddress(p.to); } catch { throw new Error('unknown payload'); }
    if (p.to === this.me.address) throw new Error('unknown payload');
    const at = within(p.at, FIRST, this.clock());
    const received = this.#latest();
    const file = p.kind === 'file' ? this.#fileOf(p.file) : null;
    if (p.kind === 'text' && typeof p.text === 'string') {
      this.#keep(env.from, p.to, { id: p.id, dir: 'out', kind: 'text', text: cleanText(p.text), at, received, status: 'sent', copy: true, ...this.#fromGone(env) }, false);
    } else if (file && Array.isArray(env.blobs) && env.blobs.includes(file.blob)) {
      this.#keep(env.from, p.to, { id: p.id, dir: 'out', kind: 'file', file: { ...file, copy: true }, at, received, status: 'sent', copy: true, ...this.#fromGone(env) }, false);
    } else if (p.kind === 'seen' && Array.isArray(p.ids)) {
      const conv = d.convs[p.to];
      if (!Array.isArray(conv)) return;
      const named = new Set(p.ids.slice(0, MAX_IDS));
      this.#see(conv, (m) => named.has(m.id));
    } else if ((p.kind === 'block' && this.#takeBlock(p, gone)) || (p.kind === 'delete' && this.#takeDelete(p, gone))) {
      // Taken.
    } else {
      throw new Error('unknown payload');
    }
  }

  // ── Receiving ──

  // #lookUp reads the directory again for a message from a device not known
  // yet, or with a certificate not signed by the key this app holds, as when
  // the sender's organization set up its server again; that also drops any
  // device the person no longer has. It does so once a batch for each
  // organization, as tried records, and reports whether the list was read if
  // it had to be.
  async #lookUp(env, tried) {
    const { domain } = parseAddress(env.from);
    const pin = own(this.vault.data.pins, env.from);
    const pinned = own(pin && pin.devices, env.fromDevice) || own(pin && pin.gone, env.fromDevice);
    const key = this.orgKey(domain);
    if (key && pinned && checkCert(env.fromCert, key, domain)) return true;
    if (!tried.has(domain)) tried.set(domain, await this.#syncNow(true).then(() => true, () => false));
    return tried.get(domain);
  }

  // #open opens one message. read is false when the list had to be read for
  // it and could not be. A sender this app cannot check now, for that or as
  // their organization's key is not confirmed, makes the message wait
  // (Unchecked).
  async #open(env, read) {
    const { domain } = parseAddress(env.from);
    if (!env.fromCert || env.fromCert.address !== env.from || env.fromCert.device !== env.fromDevice || !this.#accept(env.fromCert)) {
      if (!read || (!this.orgKey(domain) && this.#notConfirmed(domain))) throw new Unchecked();
      throw new Error('sender not verified');
    }
    // What a device sent while its person had it is here within 30 days of
    // when it went. After that it can only be someone else who holds it now,
    // with a server that still takes it in.
    const went = this.#wentAt(env.from, env.fromDevice);
    if (went !== null && this.clock() - went > LATE) {
      throw new TooLate(`A message came from a device that ${env.fromCert.name} no longer has. It was refused.`);
    }
    const from = Signal.ProtocolAddress.new(env.from, env.fromDevice);
    const body = unb64(env.body);
    let plain;
    if (env.type === Signal.CiphertextMessageType.PreKey) {
      plain = await Signal.signalDecryptPreKey(Signal.PreKeySignalMessage.deserialize(body), from, this.#self(),
        this.sessions, this.identity, this.prekeys, this.signed, this.kyber);
    } else if (env.type === Signal.CiphertextMessageType.Whisper) {
      plain = await Signal.signalDecrypt(Signal.SignalMessage.deserialize(body), from, this.#self(), this.sessions, this.identity);
    } else {
      throw new Error('unknown message type');
    }
    try {
      const p = JSON.parse(unpad(Buffer.from(plain)).toString('utf8'));
      if (p && typeof p === 'object' && !Array.isArray(p)) return p;
    } catch { /* said below */ }
    // Only that it does not read: what it says stays out of the log (C139).
    throw new Error('bad payload');
  }

  // #wentAt is when a device stopped being its person's: when the directory
  // first left it out, or the day the person left. Null is one they have.
  #wentAt(address, id) {
    if (this.#left(address)) return this.vault.data.left[address].at;
    const pin = own(this.vault.data.pins, address);
    const gone = own(pin && pin.gone, id);
    return gone ? gone.at : null;
  }

  // #fromGone says whether a message came from a device that the directory
  // listed once and lists no more. It may have been on the way when the
  // device was removed, or be from whoever holds it now, so it says so.
  #fromGone(env) {
    const pin = own(this.vault.data.pins, env.from);
    const gone = own(pin && pin.gone, env.fromDevice);
    return gone && !gone.unlisted ? { gone: true } : {};
  }

  async #receive(envs) {
    this.#countKept();
    const receipts = [];
    const when = { arrived: this.clock(), received: this.#latest() };
    const tried = new Map();
    for (const env of envs) {
      // A message from a sender whose earlier ones wait goes behind them, in
      // the order it came; so does one whose sender cannot be checked now.
      if (this.#waitingFrom(env.from) || await this.#take(env, when, receipts, tried) === 'wait') this.#wait(env, when);
    }
    // State first, then acknowledge: a crash in between means the server sends
    // the message again and libsignal reports it as a duplicate. What waits
    // to be checked is in the vault by then.
    await this.vault.save();
    await this.api('POST', '/api/v1/inbox/ack', { body: { ids: envs.map((e) => e.id) } });
    this.changed();
    await this.#sendReceipts(receipts);
  }

  // #take opens one message and keeps what it says, with a receipt for what
  // it kept. It reports 'wait' for one whose sender cannot be checked now;
  // any other that does not open is dropped, with a line in the conversation.
  // tried is null for a message that waited: the list was just read.
  //
  // The keys a message moves on, what it says and its receipt go into the
  // vault together, with done, what else the caller has to change with them.
  // Another save may come at any moment, as of a message being written: one
  // that saw the keys alone would lose the message for good if the app
  // stopped then, as it does not open a second time.
  async #take(env, when, receipts, tried, done = () => {}) {
    // What is odd about it is said as it is opened.
    const read = !tried || await this.#lookUp(env, tried).catch(() => true);
    return this.#together(async () => {
      const r = await this.#takeNow(env, when, receipts, read);
      if (r !== 'wait') done();
      return r;
    });
  }

  // #together runs f with no save of the vault among its steps.
  #together(f) {
    return typeof this.vault.together === 'function' ? this.vault.together(f) : f();
  }

  // #takeNow is #take once the list was read, if it had to be. A sender this
  // app did not know, with no pin and no conversation, is kept only once
  // something they sent is, or the list names them: otherwise the pin and
  // the session the message made go, and no line is left, or a partner could
  // make up senders without end, each staying for good (S31).
  async #takeNow(env, when, receipts, read) {
    const d = this.vault.data;
    const talked = () => Array.isArray(own(d.convs, env.from)) && d.convs[env.from].length > 0;
    const listed = () => d.people.some((p) => p.address === env.from);
    const known = Object.hasOwn(d.pins, env.from) || talked();
    const session = `${env.from}.${env.fromDevice}`;
    const hadSession = Object.hasOwn(d.signal.sessions, session);
    try {
      return await this.#takeOne(env, when, receipts, read, () => known || listed());
    } finally {
      if (!known && !talked() && !listed()) {
        delete d.pins[env.from];
        if (!hadSession) delete d.signal.sessions[session];
      }
    }
  }

  // #takeOne opens and keeps a message for #takeNow; known says whether its
  // sender is known by now, so a line may say what became of it.
  async #takeOne(env, when, receipts, read, known) {
    try {
      const p = await this.#open(env, read);
      if (p.v !== 1 || typeof p.id !== 'string' || !ID.test(p.id)) throw new Error('unknown payload');
      if (env.from === this.me.address) {
        this.#fromOwn(p, env);
        return;
      }
      // Opened so the keys stay in step; nothing from a blocked person is kept or answered.
      if (this.#blocked(env.from)) return;
      // A sender's clock dates a message no later than it came.
      const at = within(p.at, FIRST, when.arrived);
      const { received } = when;
      const file = p.kind === 'file' ? this.#fileOf(p.file) : null;
      if (p.kind === 'text' && typeof p.text === 'string') {
        if (this.#keep(env.from, env.from, { id: p.id, dir: 'in', kind: 'text', text: cleanText(p.text), at, received, ...this.#fromGone(env) }, known())) {
          this.#queueReceipt(receipts, env.from, p.id);
        }
      } else if (file && Array.isArray(env.blobs) && env.blobs.includes(file.blob)) {
        if (this.#keep(env.from, env.from, { id: p.id, dir: 'in', kind: 'file', file, at, received, ...this.#fromGone(env) }, known())) {
          this.#queueReceipt(receipts, env.from, p.id);
        }
      } else if (p.kind === 'receipt' || p.kind === 'read') {
        applyReceipt(own(this.vault.data.convs, env.from), p.kind === 'read' ? 'read' : 'delivered', p.ids, p.at, when.arrived);
      } else if (p.kind === 'file' || p.kind === 'text') {
        throw new Error('unknown payload');
      }
    } catch (e) {
      if (e instanceof Unchecked) return 'wait';
      if (e && e.code === Signal.ErrorCode.DuplicatedMessage) return;
      this.log(`a message from ${env.from} could not be opened: ${e.message}`);
      if (!known()) return;
      if (e instanceof TooLate) {
        this.#dropLine(env.from, 'late', (n) => (n > 1 ? `${n} messages came today from devices that ${env.fromCert.name} no longer has. They were refused.` : e.message));
      } else {
        this.#dropLine(env.from, 'unopened', (n) => (n > 1 ? `${n} messages could not be opened today and were dropped.` : 'A message could not be opened and was dropped.'));
      }
    }
  }

  // ── What is kept of what comes (S37) ──
  //
  // Each day, what one sender and one organization send is kept up to
  // SENDER_DAY and DOMAIN_DAY, and all messages up to KEPT_MOST. What comes
  // past that is opened, so the keys stay in step, and not kept; the
  // conversation says so once a day. The day's counts are kept in memory: a
  // restart begins the day again, and KEPT_MOST holds all the same.

  // #intake is one day's counts: from is what each sender and organization
  // sent, told what was said of them, lines the line of each kind in each
  // conversation, and dropped how many conversations of each organization's
  // people got a line for what was dropped.
  #intake = { day: '' };

  // #today gives the counts of the day it is, by UTC, begun anew with it.
  #today() {
    const day = new Date(this.#latest()).toISOString().slice(0, 10);
    if (this.#intake.day !== day) this.#intake = { day, from: new Map(), told: new Set(), lines: new Map(), dropped: new Map() };
    return this.#intake;
  }

  #kept = 0;
  #full = false;

  // #countKept counts what the messages kept take, before a batch is opened.
  #countKept() {
    let n = 0;
    for (const conv of Object.values(this.vault.data.convs)) if (Array.isArray(conv)) for (const m of conv) if (m && typeof m === 'object') n += sizeOf(m);
    this.#kept = n;
    // Full until there is room for a few more of the largest.
    if (this.#full && n <= KEPT_MOST - (1 << 20)) { this.#full = false; this.changed(); }
  }

  // #keep keeps a message from sender in the conversation with address, as
  // #store does, if there is room for it today and in all, and reports
  // whether it kept it. One that finds no room leaves a line there once a
  // day, if line is set: not for a stranger, nor for a copy from another of
  // this person's devices. One the person deleted before it came, or that
  // comes again since, is not kept, and nothing is said.
  #keep(sender, address, msg, line) {
    if (this.#wasDeleted(address, msg.dir, msg.id)) return false;
    const size = sizeOf(msg);
    const { from, told } = this.#today();
    const { domain } = parseAddress(sender);
    const one = from.get(sender) || { count: 0, bytes: 0 };
    const all = from.get('@' + domain) || { count: 0, bytes: 0 };
    const over = (c, most) => c.count >= most.count || c.bytes + size > most.bytes;
    const why = this.#kept + size > KEPT_MOST ? 'full' : over(one, SENDER_DAY) ? 'sender' : over(all, DOMAIN_DAY) ? 'domain' : null;
    if (why) {
      if (why === 'full' && !this.#full) { this.#full = true; this.changed(); }
      if (told.has(`${why} ${address}`)) return false;
      told.add(`${why} ${address}`);
      this.log(`messages from ${sender} are not kept today: ${why === 'full' ? 'this computer keeps no more' : `too many from ${why === 'sender' ? 'one person' : domain}`}`);
      if (!line) return false;
      this.#dropLine(address, why, () => (why === 'full' ? 'This computer holds as many messages as it can keep, so this one and those after it were not kept.'
        : why === 'sender' ? 'More messages came from this person today than this computer keeps from one person in a day, so the rest of today\'s were not kept.'
        : `More messages came from ${domain} today than this computer keeps from one organization in a day, so the rest of today's from there were not kept.`));
      return false;
    }
    if (!this.#store(address, msg)) return false;
    from.set(sender, { count: one.count + 1, bytes: one.bytes + size });
    from.set('@' + domain, { count: all.count + 1, bytes: all.bytes + size });
    this.#kept += size;
    return true;
  }

  // #dropLine says in a conversation that a message from address was
  // dropped, as #line does: one line of a kind a day, in at most LINES_DAY
  // conversations with one organization's people. Someone blocked leaves no
  // line there (S32).
  #dropLine(address, kind, text) {
    if (address === this.me.address || !/^[a-z0-9._-]+@[a-z0-9.-]+$/.test(address || '') || this.#blocked(address)) return;
    const { lines, dropped } = this.#today();
    if (!lines.has(`${address} ${kind}`)) {
      const domain = address.slice(address.indexOf('@') + 1);
      const n = (dropped.get(domain) || 0) + 1;
      dropped.set(domain, n);
      if (n === LINES_DAY + 1) this.log(`messages from ${domain} are dropped in too many conversations today: no more lines say so`);
      if (n > LINES_DAY) return;
    }
    this.#line(address, kind, text);
  }

  // #queueReceipt puts a receipt for a message just kept in the outbox, with
  // those for others of the same batch, which receipts holds. It goes into
  // the vault with the message, so a lost acknowledgement loses none: the
  // batch that comes again is all duplicates, which get none. One for someone
  // blocked later in the batch leaves the outbox with what else waits for
  // them. Someone who left gets none.
  #queueReceipt(receipts, to, id) {
    if (this.#left(to)) return;
    const box = this.vault.data.outbox;
    let item = receipts.findLast((r) => r.to === to);
    if (!item || item.payload.ids.length >= MAX_IDS || !box.includes(item)) {
      item = { to, payload: { v: 1, kind: 'receipt', id: newId(), ids: [], at: this.clock() } };
      box.push(item);
      receipts.push(item);
    }
    item.payload.ids.push(id);
  }

  // #sendReceipts tries the receipts of a batch once it is saved, those that
  // are still to go.
  async #sendReceipts(receipts) {
    for (const item of receipts) {
      if (this.vault.data.outbox.includes(item)) await this.#first(item).catch((e) => this.log('receipt not sent: ' + e.message));
    }
  }

  // ── Messages that wait to be checked ──
  //
  // A message whose sender this app cannot check now is acknowledged, so it
  // holds up no other mail on the server, and kept in the vault as it came,
  // until the list is read again (S42). It opens then if its sender checks
  // out, waits on while they still cannot be checked, and is dropped with a
  // line otherwise. Later ones from the same sender wait behind it.

  // #waitingFrom says whether a message from address waits to be checked.
  #waitingFrom(address) {
    const w = this.vault.data.waiting;
    return Array.isArray(w) && w.some((x) => x && x.env && x.env.from === address);
  }

  // #wait keeps a message to open once its sender can be checked: at most
  // WAITING_MOST of them, of WAITING_BYTES in all. One past them is dropped
  // with a line, as a message that cannot be opened is.
  #wait(env, when) {
    const d = this.vault.data;
    if (!Array.isArray(d.waiting)) d.waiting = [];
    if (d.waiting.some((w) => w && w.env && w.env.id === env.id)) return;
    const kept = { id: env.id, from: env.from, fromDevice: env.fromDevice, fromCert: env.fromCert, type: env.type, body: env.body,
      ...(Array.isArray(env.blobs) ? { blobs: env.blobs } : {}) };
    const size = JSON.stringify(kept).length;
    if (d.waiting.length >= WAITING_MOST || d.waiting.reduce((n, w) => n + (w && w.size > 0 ? w.size : 0), size) > WAITING_BYTES) {
      this.log(`a message from ${env.from} was dropped: too many wait for their senders to be checked`);
      this.#dropLine(env.from, 'unchecked', (n) => (n > 1 ? `${n} messages could not be checked today, as too many others wait to be, and were dropped.`
        : 'A message could not be checked, as too many others wait to be, and was dropped.'));
      return;
    }
    d.waiting.push({ env: kept, size, arrived: when.arrived, received: when.received });
  }

  // #openWaiting opens, in the order they came, the messages that wait to be
  // checked, once the list was read; those whose sender still cannot be
  // checked wait on, all from the same organization alike. What waited
  // WAITING_DAYS by both clocks is dropped with a line: one that jumps drops
  // none (F16). Each leaves the list in the change that opens it, so a save
  // on the way loses none.
  async #openWaiting() {
    const d = this.vault.data;
    if (!Array.isArray(d.waiting) || !d.waiting.length) return;
    this.#countKept();
    const receipts = [];
    const now = this.#earliest();
    for (const w of [...d.waiting]) {
      const done = () => { d.waiting = d.waiting.filter((x) => x !== w); };
      if (!w || !w.env || typeof w.env !== 'object') {
        done();
      } else if (!(now - w.received <= WAITING_DAYS)) {
        this.log(`a message from ${w.env.from} was dropped: its sender could not be checked for 30 days`);
        this.#dropLine(w.env.from, 'waited', (n) => (n > 1 ? `${n} messages waited 30 days for their sender to be checked, and were dropped.`
          : 'A message waited 30 days for its sender to be checked, and was dropped.'));
        done();
      } else {
        await this.#take(w.env, w, receipts, null, done);
      }
    }
    if (!d.waiting.length) delete d.waiting;
    await this.vault.save();
    this.changed();
    await this.#sendReceipts(receipts);
  }

  // pollOnce fetches and opens waiting messages; wait makes it a long poll,
  // which signal ends early.
  pollOnce(wait = false, signal = undefined) {
    return this.api('GET', '/api/v1/inbox' + (wait ? '?wait=1' : ''), { timeout: 45000, signal }).then((res) => {
      if (res.directory !== undefined && this.directory !== undefined && res.directory !== this.directory) this.directoryChanged = true;
      if (!res.envelopes.length) {
        // A computer that answers the code shown here wakes this wait.
        if (this.#link) this.emit('link');
        return 0;
      }
      return this.serial(() => this.#receive(res.envelopes)).then(() => res.envelopes.length);
    });
  }

  // refreshKeys tops up the one-time prekeys on the server, forgets those
  // handed out long ago, and replaces the signed pair when it is due. The
  // loop calls it every minute. The pair is seen to even when the top-up
  // fails (S4).
  async refreshKeys() {
    await this.serial(async () => {
      const held = await this.api('GET', '/api/v1/prekeys');
      let failed = null;
      try {
        await this.#topUp(held);
      } catch (e) {
        failed = e;
      }
      await this.#rotate(held);
      if (failed) throw failed;
    });
  }

  // #topUp looks after the one-time prekeys (S12, S29). Those the server no
  // longer holds are noted as handed out when first seen so, and forgotten
  // KEEP_REPLACED later; past PREKEY_GONE of them, the first handed out go
  // first. A server from before it named its ids tells only how many it
  // holds: then the first made go first past PREKEY_GONE, as such a server
  // hands out the oldest first. A batch the server refused is offered again,
  // and no other is made meanwhile; one whose upload got no answer may have
  // been taken and handed out, so it is never offered again.
  async #topUp(held) {
    const s = this.vault.data.signal;
    const at = (s.preKeyAt ||= {});
    const now = this.clock();
    // Only a list the server could hold is believed.
    const ids = Array.isArray(held.ids) && held.ids.length <= PREKEY_HELD && held.ids.every(preKeyId) ? new Set(held.ids) : null;
    const pending = (s.pendingPreKeys || []).filter((id) => Object.hasOwn(s.prekeys, id));
    let changed = false;
    const forget = (id) => {
      delete s.prekeys[id];
      delete at[id];
      changed = true;
    };
    const loose = [];
    for (const key of Object.keys(s.prekeys)) {
      const id = Number(key);
      // A key from before this was noted counts as made first of all.
      if (!at[id]) {
        at[id] = { made: 0 };
        changed = true;
      }
      if (ids && ids.has(id)) {
        if (at[id].gone !== undefined) {
          delete at[id].gone;
          changed = true;
        }
        continue;
      }
      if (pending.includes(id)) continue;
      if (ids && at[id].gone === undefined) {
        at[id].gone = now;
        changed = true;
      }
      if (at[id].gone !== undefined && now - at[id].gone > KEEP_REPLACED) forget(id);
      else loose.push(id);
    }
    if (loose.length > PREKEY_GONE) {
      const when = (id) => at[id].gone ?? at[id].made;
      loose.sort((x, y) => when(x) - when(y) || at[x].made - at[y].made || x - y);
      for (const id of loose.slice(0, loose.length - PREKEY_GONE)) forget(id);
    }
    const usable = ids ? [...ids].filter((id) => Object.hasOwn(s.prekeys, id)).length : held.count;
    if (!(usable < PREKEY_LOW)) {
      if (changed) await this.vault.save();
      return;
    }
    let preKeys = [];
    for (const id of pending) preKeys.push({ id, pub: b64((await this.prekeys.getPreKey(id)).publicKey().serialize()) });
    if (!preKeys.length) {
      preKeys = await this.#newPreKeys(ids || new Set());
      s.pendingPreKeys = preKeys.map((k) => k.id);
    }
    await this.vault.save();
    try {
      await this.api('POST', '/api/v1/prekeys', { body: { preKeys } });
    } catch (e) {
      // A server that answered no took none of them.
      if (!(e instanceof HttpError) || e.status < 400 || e.status >= 500) {
        delete s.pendingPreKeys;
        await this.vault.save();
      }
      throw e;
    }
    delete s.pendingPreKeys;
    await this.vault.save();
  }

  // #rotate replaces the signed prekey and its post-quantum partner once a
  // week, and forgets a replaced pair once no message can name it. A pair the
  // server has not taken yet is offered again, never made anew, and a server
  // that holds another pair, as a restored copy may, gets the current one back.
  async #rotate(held) {
    const s = this.vault.data.signal;
    const now = this.clock();
    const current = s.current || 1;
    const retired = s.retired || [];
    const kept = retired.filter((r) => now - r.at <= KEEP_REPLACED);
    if (kept.length !== retired.length) {
      for (const r of retired) {
        if (kept.includes(r)) continue;
        delete s.signed[r.id];
        delete s.kyber[r.id];
        s.kyberUsed = s.kyberUsed.filter((u) => !u.startsWith(`${r.id}:`));
      }
      s.retired = kept;
      await this.vault.save();
    }
    if (!s.signed[current] || !s.kyber[current]) return;
    let id = s.next;
    if (id !== undefined && !(s.signed[id] && s.kyber[id])) {
      id = undefined;
      delete s.next;
    }
    // One dated well ahead was made while this computer's clock was: it is
    // replaced too, not kept until that day comes.
    if (id === undefined && Math.abs(now - (await this.signed.getSignedPreKey(current)).timestamp()) >= ROTATE_EVERY) {
      id = current + 1;
      await this.#makePair(await this.identity.getIdentityKey(), id);
      s.next = id;
      await this.vault.save();
    }
    if (id === undefined) {
      // Only an id the server could hold is believed.
      const other = (n) => Number.isInteger(n) && n >= 1 && n <= 2 ** 24 && n !== current;
      if (other(held.signed) || other(held.kyber)) {
        await this.api('POST', '/api/v1/prekeys', { body: { preKeys: [], ...(await this.#pair(current)) } });
      }
      return;
    }
    await this.api('POST', '/api/v1/prekeys', { body: { preKeys: [], ...(await this.#pair(id)) } });
    s.retired = [...(s.retired || []), { id: current, at: now }];
    s.current = id;
    delete s.next;
    await this.vault.save();
  }

  // start keeps the app in touch with its server until stop().
  async start() {
    if (this.running) return;
    // A stop while it starts ends this start too.
    const round = ++this.#round;
    // What the organization no longer keeps goes first, and every ten minutes
    // after, even while the server cannot be reached or once this app was
    // removed.
    const tidy = () => this.#tidy().catch((e) => this.log('old messages stay for now: ' + e.message));
    if (!this.pruner) {
      this.pruner = setInterval(tidy, 10 * 60000);
      this.pruner.unref?.();
    }
    await tidy();
    // A removed app asks its server nothing more, and one joining again has
    // nothing to ask yet.
    if (!this.joined || this.vault.data.removed) return;
    await this.serial(() => this.#unsent()).catch((e) => this.log('messages being sent stay as they are: ' + e.message));
    if (round !== this.#round) return;
    this.running = true;
    this.online = false;
    // A new start knows of no trouble yet.
    this.#trouble = null;
    this.#fails = 0;
    // A stopped loop starts nothing more: the step in hand ends, and the loop
    // with it, even if a newer one runs. stop() ends the long poll at once.
    const live = () => this.running && round === this.#round;
    const cancel = new AbortController();
    this.#cancel = cancel;
    const loop = async () => {
      // When the contacts are read next, and none before syncAfter, after a
      // read that got no answer from the server.
      let syncAt = 0;
      let syncAfter = 0;
      while (live()) {
        try {
          // A change in the directory is read at once, but no sooner than
          // DIRECTORY_GAP after the last read: a partner changing its own
          // every few seconds makes no app check every certificate again
          // as often (S50).
          const changed = this.directoryChanged && !(this.ticks() - this.syncedAt < Engine.DIRECTORY_GAP);
          if (this.ticks() >= syncAfter && (changed || this.ticks() >= syncAt)) {
            try {
              await this.syncContacts();
              syncAt = this.ticks() + SYNC_EVERY;
            } catch (e) {
              // Mail still goes and comes while the contacts cannot be read:
              // a partner, or the server, too slow to list them holds up no
              // message. What the app refuses to take stops the round.
              // A round that could not sign in ends here: the keys and the
              // mail would only ask again (C101).
              if (!this.token || (!(e instanceof HttpError) && !(e instanceof Unreachable))) throw e;
              syncAt = syncAfter = this.ticks() + SYNC_AGAIN;
              this.log('contacts not read: ' + e.message);
            }
            if (!live()) break;
            // Keys not refreshed hold up no message either: they are seen to
            // again at the next read of the contacts (S29).
            await this.refreshKeys().catch((e) => this.log('keys not refreshed: ' + e.message));
          }
          if (!live()) break;
          // Nothing is sent while the server cannot be reached, so no
          // message is encrypted again for nothing. Once it answers, what
          // waits in the outbox goes at once.
          if (!this.online) {
            await this.pollOnce();
            this.#retryAt = 0;
          }
          if (!live()) break;
          // After the first poll, so what another device changed meanwhile is
          // known here first.
          await this.passBlocks().catch((e) => this.log('blocks not passed on: ' + e.message));
          if (!live()) break;
          await this.flushOutbox();
          if (!live()) break;
          if (!this.online) {
            this.online = true;
            this.#fails = 0;
            this.changed();
          }
          await this.pollOnce(true, cancel.signal);
        } catch (e) {
          // What a stop cut off, as the long poll, is no trouble.
          if (!live()) break;
          // The window says what stopped the round (C101). The network, or
          // the server busy, is tried again soon. What does not pass by
          // itself, such as a refusal or a wrong date, is tried less and less
          // often, and at once when the window comes to the front, as the
          // person may have just set it right. An app the server is too old
          // for, or that it does not know, asks again only now and then.
          const trouble = troubleOf(e);
          const network = trouble.kind === 'network';
          this.#fails = network ? 0 : this.#fails + 1;
          const wait = this.outdated || (this.vault.data && this.vault.data.unknown) ? 60000
            : network ? Engine.RETRY_NETWORK : Math.min(Engine.RETRY_MOST, Engine.RETRY_FIRST * 2 ** Math.min(this.#fails - 1, 20));
          const was = this.#trouble;
          this.#trouble = trouble.kind === 'date' ? { ...trouble, date: this.clock() } : trouble;
          if (this.online || !was || was.kind !== trouble.kind || was.text !== trouble.text) {
            this.online = false;
            this.changed();
          }
          this.log(`connection problem (${trouble.kind}, next try in ${Math.round(wait / 1000)} s): ${e.message}`);
          await this.#pause(wait, !network);
        }
      }
    };
    this.loop = loop();
  }

  #round = 0;
  // #cancel ends the long poll of the round in hand.
  #cancel = null;

  // What an erase deleted, what was held after one once its days are over,
  // and what was set aside once the app joined again, is saved under a new
  // key, so no copy of the vault from before, wherever one was left, can be
  // opened (S33).
  #renewKey = false;

  // #saveVault saves, under a new key when something went for good since.
  async #saveVault() {
    if (!this.#renewKey || typeof this.vault.renew !== 'function') return this.vault.save();
    if (await this.vault.renew()) this.#renewKey = false;
  }

  // #saveErased saves what an erase left. When that cannot be written and
  // nothing is held to come back, the vault is deleted instead, which needs
  // no room: what the organization chose to delete does not stay because a
  // disk is full (C68). The app then starts as a new one.
  async #saveErased(held) {
    try {
      await this.#saveVault();
    } catch (e) {
      if (held || typeof this.vault.remove !== 'function') throw e;
      this.log(`the vault could not be written after an erase, so it was deleted: ${e.message}`);
      await this.vault.remove();
    }
  }
  // #trouble is what stopped the last round, and #fails how many rounds in a
  // row something that does not pass by itself did.
  #trouble = null;
  #fails = 0;
  // #waiting is the wait between two rounds, while the loop waits.
  #waiting = null;

  // #pause waits ms between two rounds. stop() ends the wait, and so does
  // retryNow() when early is set.
  #pause(ms, early) {
    let mine;
    return new Promise((resolve) => {
      const timer = setTimeout(resolve, ms);
      mine = { early, since: this.ticks(), end: () => { clearTimeout(timer); resolve(); } };
      this.#waiting = mine;
    }).finally(() => {
      if (this.#waiting === mine) this.#waiting = null;
    });
  }

  // retryNow ends the wait after a failure that does not pass by itself, as
  // the window comes to the front, once RETRY_WAKE has passed since it.
  retryNow() {
    const w = this.#waiting;
    if (!w || !w.early || this.ticks() - w.since < Engine.RETRY_WAKE) return false;
    w.end();
    return true;
  }

  // #unsent settles messages still 'sending' as the app starts: one whose
  // payload is in the outbox waits there, and one from before the outbox
  // kept them was cut off and is shown as not sent.
  async #unsent() {
    const d = this.vault.data;
    const waiting = new Set(d.outbox.map((item) => item.payload && item.payload.id));
    let changed = false;
    for (const conv of Object.values(d.convs)) {
      for (const m of conv) {
        if (m.dir !== 'out' || m.status !== 'sending') continue;
        if (waiting.has(m.id)) {
          m.status = 'waiting';
        } else {
          m.status = 'failed';
          m.reason = CLOSED;
        }
        changed = true;
      }
    }
    if (changed) { await this.vault.save(); this.changed(); }
  }

  // Engine.STOP_WAIT is how long the app, as it quits, waits for what it is
  // sending now. Tests shorten it.
  static STOP_WAIT = 3000;

  // Engine.DIRECTORY_GAP is the least time between a read of the contacts
  // and one for a change in the directory. Tests shorten it.
  static DIRECTORY_GAP = 30000;

  // Engine.RETRY_* are the waits between rounds after a failure (C101): the
  // network, or the server busy, is tried again after RETRY_NETWORK; what
  // does not pass by itself after RETRY_FIRST, then twice as long each time,
  // up to RETRY_MOST, and at once when the window comes to the front, at
  // most every RETRY_WAKE. Tests shorten them.
  static RETRY_NETWORK = 5000;
  static RETRY_FIRST = 15000;
  static RETRY_MOST = 5 * 60000;
  static RETRY_WAKE = 10000;

  // #stops counts how often stop had waited for what was to end.
  #stops = 0;

  // stop ends the loop, and a start on its way. The step in hand, and what
  // is being sent now, may end first, for at most STOP_WAIT; nothing more
  // starts, so nothing is asked of the server after it. The long poll ends at
  // once. What the wait cuts off stays in the outbox. A message on its way
  // into the vault gets there first, however long the disk takes.
  async stop() {
    this.running = false;
    const round = ++this.#round;
    if (this.#waiting) this.#waiting.end();
    if (this.#cancel) this.#cancel.abort();
    clearTimeout(this.#waker);
    clearInterval(this.pruner);
    this.pruner = null;
    let timer;
    await Promise.race([Promise.allSettled([this.queue, this.loop]), new Promise((r) => { timer = setTimeout(r, Engine.STOP_WAIT); timer.unref?.(); })]);
    clearTimeout(timer);
    // Unless it was started again meanwhile.
    if (this.#round === round) this.#stops++;
    await Promise.allSettled([...this.#saving.values()]);
  }

  // ── Adding and removing devices ──
  //
  // A person adds a computer from a device they already use. That device
  // shows a one-time code, the new computer sends its keys with it, both show
  // the same six-digit number, and the person approves on the device that
  // showed the code, which signs the new computer's address, name and keys.

  // #link is the code this computer shows, while it waits.
  #link = null;
  // #approved holds the keys of the devices this computer approved while it
  // runs; they need no notice here, also when the answer to that was lost
  // (F30).
  #approved = new Set();

  static parseLinkCode(text) {
    return readCode(text, 'That does not look like a code from Mohur. It looks like company.com/ABCD-EFGH-…');
  }

  // askToAdd is the new computer's side. It checks the organization, makes
  // this computer's keys and sends their public halves with the code, and
  // returns the number both screens show.
  //
  // The code and the keys are kept before they are sent. When no answer comes,
  // the server may have them, and the other computer may ask to add this one
  // by now: so this computer keeps waiting, with the same number, and asks
  // again by itself (addedYet). The same code entered again goes with the
  // same keys too. New keys would leave the person adding a computer that no
  // one has (C161).
  async askToAdd(text) {
    if (this.joined) throw new Error('This app has already joined.');
    const { domain, code } = Engine.parseLinkCode(text);
    const link = `${domain}/${code}`;
    const doc = await this.verifyOrg(domain);
    let p = this.vault.data && this.vault.data.pending;
    if (!p || !p.ask || p.ask.code !== link || p.server !== doc.server || p.orgKey !== doc.key) {
      const keys = await this.#newDevice(domain, doc);
      p = this.vault.data.pending;
      p.ask = { code: link, label: this.label, ...keys };
    }
    p.link = link;
    p.unsure = true;
    await this.vault.save();
    try {
      await this.#sendKeys(p);
    } catch (e) {
      if (e instanceof HttpError && e.status < 500) {
        delete p.link;
        await this.vault.save();
        throw e;
      }
      this.log('no certain answer to adding this computer: ' + e.message);
    }
    return { org: doc.name, domain, number: linkNumber(link, p.identityKey, p.authKey), ...this.#againstKept(doc) };
  }

  // #sendKeys sends this computer's keys with the code, and notes once the
  // server has them. A server of version 0.2.0 refuses a code it already took,
  // from the same computer too, so a refusal counts only when the server does
  // not know this computer by the code either.
  async #sendKeys(p) {
    try {
      await this.net.request('POST', `https://${p.server}/api/v1/devices/link/ask`, { body: p.ask, app: this.appVersion });
    } catch (e) {
      if (!(e instanceof HttpError) || e.status !== 403) throw e;
      await this.#askedWith(p).catch((why) => { throw why instanceof HttpError && why.status === 403 ? e : why; });
    }
    delete p.unsure;
    await this.vault.save();
  }

  // #askedWith asks the server what became of this computer.
  #askedWith(p) {
    return this.net.request('POST', `https://${p.server}/api/v1/devices/link/result`, { body: { code: p.link, authKey: p.authKey } });
  }

  // addedYet asks whether the person approved this computer. Once they did,
  // it takes the certificate the organization signed, and the app is joined.
  // While it is not certain that the server has this computer's keys, they
  // are sent again first.
  async addedYet() {
    if (this.joined) throw new Error('This app has already joined.');
    const p = this.vault.data && this.vault.data.pending;
    if (!p || !p.link) throw new Error('Enter a code first.');
    let res;
    try {
      if (p.unsure) await this.#sendKeys(p);
      res = await this.#askedWith(p);
    } catch (e) {
      // Cancelled, out of time or spent by another computer: a new code
      // starts again.
      if (e instanceof HttpError && e.status === 403) {
        delete p.link;
        await this.vault.save();
      }
      throw askedAgain(e);
    }
    if (res && res.state === 'waiting') return { state: 'waiting' };
    if (!res || res.state !== 'added') throw new Error('Your server gave an answer this app does not know.');
    return { state: 'added', ...(await this.#joined(res.cert)) };
  }

  // forgetLink lets the new computer start again with another code, or with
  // an invite. The keys it made are replaced then; with the same code they
  // are used again.
  async forgetLink() {
    if (this.joined) throw new Error('This app has already joined.');
    const p = this.vault.data && this.vault.data.pending;
    if (!p || !p.link) return;
    delete p.link;
    await this.vault.save();
  }

  // showCode asks this person's server for a code that adds a computer to
  // their account. It works once, for ten minutes; a newer one replaces it.
  // Only the server says when the time is over: by this computer's clock,
  // which may be hours off, a code could be over as it is shown (C39).
  async showCode() {
    const res = await this.api('POST', '/api/v1/devices/link', { body: {} });
    const { domain, code } = Engine.parseLinkCode(res && res.code);
    if (domain !== this.me.domain || typeof res.link !== 'string') {
      throw new Error('Your server gave an answer this app does not know.');
    }
    this.#link = { code: `${domain}/${code}`, shown: res.code.trim(), id: res.link, asked: null };
    return { code: this.#link.shown };
  }

  // codeAnswered says what became of the code shown here: still waiting, or a
  // computer sent its keys with it, with that computer's name and the number
  // the two screens share. 'over' is a code cancelled, out of time or
  // replaced, with which nothing was added; 'added' is one approved here
  // whose answer was lost.
  async codeAnswered() {
    const l = this.#link;
    if (!l) return { state: 'over' };
    let res = null;
    try {
      res = await this.api('GET', '/api/v1/devices/link');
    } catch (e) {
      if (!(e instanceof HttpError) || e.status !== 404) throw askedAgain(e);
    }
    if (this.#link !== l) return { state: 'over' };
    if (!res || res.link !== l.id) {
      if (l.approved) {
        await this.syncContacts(true).catch((e) => { throw askedAgain(e); });
        const mine = this.vault.data.pins[this.me.address];
        if (this.#link === l && mine && Object.values(mine.devices).some((d) => d.identityKey === l.asked.identityKey)) {
          this.#link = null;
          return { state: 'added', label: deviceName(l.asked.label) };
        }
      }
      this.#link = null;
      return { state: 'over' };
    }
    const a = res.asked;
    if (!a) return { state: 'waiting', code: l.shown };
    if (typeof a.label !== 'string' || !newKeysLookRight(a.identityKey, a.authKey)) {
      this.#link = null;
      return { state: 'over' };
    }
    l.asked = { label: a.label, identityKey: a.identityKey, authKey: a.authKey };
    return { state: 'asked', code: l.shown, label: deviceName(a.label), number: linkNumber(l.code, a.identityKey, a.authKey) };
  }

  // approveCode adds the computer that answered the code shown here, once the
  // person saw the same number on both screens. The signature covers the
  // link, this person's address and that computer's name and keys, so the
  // server can add no other computer with it.
  async approveCode() {
    const l = this.#link;
    if (!l || !l.asked) throw new Error('No computer has answered the code yet.');
    const key = crypto.createPrivateKey({ key: unb64(this.me.auth), format: 'der', type: 'pkcs8' });
    const sig = sign(key, ContextLink, l.id, this.me.address, l.asked.label, l.asked.identityKey, l.asked.authKey);
    // From here on the server may have added it, whatever is heard of it.
    l.approved = true;
    this.#approved.add(l.asked.identityKey);
    const res = await this.api('POST', '/api/v1/devices/link/approve', { body: { link: l.id, sig } }).catch((e) => {
      throw e instanceof Unreachable ? new Unreachable('Your server did not answer. If this question stays, press Add again.') : e;
    });
    this.#link = null;
    // The computer is added once the server said so; the list read after
    // that shows it, or the next one does. Whom this person blocked goes to
    // it at once, before anyone else knows of it.
    await this.syncContacts(true).catch((e) => this.log('contacts not read after adding a computer: ' + e.message));
    await this.passBlocks().catch((e) => this.log('blocks not passed on: ' + e.message));
    return { device: res.device };
  }

  // cancelCode ends the code shown here; nothing is added with it.
  async cancelCode() {
    this.#link = null;
    await this.api('POST', '/api/v1/devices/link/cancel', { body: {} });
  }

  // ownDevices lists this person's devices as their server knows them.
  async ownDevices() {
    const res = await this.api('GET', '/api/v1/devices');
    const list = Array.isArray(res && res.devices) ? res.devices.slice(0, MAX_DEVICES) : [];
    return {
      most: MAX_DEVICES,
      devices: list.filter((x) => x && Number.isInteger(x.id) && x.id > 0).map((x) => ({
        id: x.id, label: deviceName(x.label), joined: Number.isSafeInteger(x.joined) ? x.joined * 1000 : 0,
        addedBy: Number.isInteger(x.addedBy) ? x.addedBy : 0, app: typeof x.app === 'string' && APP_VERSION.test(x.app) ? x.app : '',
        this: x.id === this.me.device,
      })),
    };
  }

  // removeDevice removes one of this person's devices, signed with this
  // computer's sign-in key. It is signed out at once. When it next reaches
  // the server it deletes its keys and hides the conversations, and deletes
  // them some days later; this computer, removed from here, deletes
  // everything at once.
  async removeDevice(id) {
    if (!Number.isInteger(id) || id < 1) throw new Error('Choose a device.');
    const key = crypto.createPrivateKey({ key: unb64(this.me.auth), format: 'der', type: 'pkcs8' });
    const sig = sign(key, ContextRemove, this.me.address, String(this.me.device), String(id));
    await this.api('POST', '/api/v1/devices/remove', { body: { device: id }, sig });
    if (id === this.me.device) {
      this.token = null;
      await this.serial(() => this.signIn().catch(() => {}));
      return;
    }
    await this.syncContacts(true).catch((e) => this.log('contacts not read after removing a device: ' + e.message));
  }

  // dismissNotice takes away a notice about an added device.
  dismissNotice(id) {
    return this.serial(async () => {
      const d = this.vault.data;
      d.notices = (d.notices || []).filter((n) => n.id !== id);
      await this.vault.save();
      this.changed();
    });
  }

  // ── What the window sees ──

  // snapshot is what the window shows. The window names, in view, the
  // conversation it has open and how many of its newest messages it shows,
  // and gets those alone, not every conversation each time something changes
  // (S37). Without a view, as in tests, every conversation comes whole.
  snapshot(view) {
    if (!this.joined) {
      // A new computer that sent its keys with a code waits for the person's
      // Add, after a restart too, and shows the same number again. An app
      // joining again says whose conversations it set aside.
      const d = this.vault.data;
      const p = d && d.pending;
      const k = d && d.kept;
      const kept = k && k.me ? { kept: { org: k.me.orgName, domain: k.me.domain, ...(emptied(k) ? { empty: true } : k.held ? { until: k.held.until } : {}) } } : {};
      if (!p || !p.link) return { joined: false, ...kept };
      const { keptFate } = this.#againstKept({ domain: p.domain, key: p.orgKey });
      return { joined: false, ...kept, linking: { org: p.orgName, domain: p.domain, number: linkNumber(p.link, p.identityKey, p.authKey),
        ...(keptFate ? { keptFate } : {}) } };
    }
    const d = this.vault.data;
    const orgName = (domain) => this.#orgName(domain);
    // People who left stay listed while there is a conversation with them,
    // to be read, not written to. So does someone no longer in the
    // directory (C56, C66, C37): a person between devices after New device,
    // one who left when this app did not hear of it, one a partner no longer
    // lets this person write to, or anyone at a partner no longer connected.
    // Their name is the one last confirmed, or their address once nothing
    // confirms it, as after their organization set up its server again. A
    // conversation of notices alone stays out.
    const listed = new Set(d.people.map((p) => p.address));
    const talked = (a) => !listed.has(a) && Array.isArray(d.convs[a]) && d.convs[a].length > 0;
    const gone = Object.entries(d.left || {}).filter(([a]) => talked(a))
      .map(([address, l]) => ({ address, name: l.name, domain: parseAddress(address).domain, left: l.at }));
    const named = (a) => Boolean(own(d.pins, a)) && typeof d.pins[a].name === 'string';
    const domainOf = (a) => { try { return parseAddress(a).domain; } catch { return null; } };
    const away = Object.keys(d.convs).filter((a) => talked(a) && !this.#left(a) && a !== this.me.address && domainOf(a)
      && (named(a) || d.convs[a].some((m) => m && m.dir !== 'system')))
      .map((address) => {
        const domain = domainOf(address);
        const o = domain !== this.me.domain && own(d.orgs, domain);
        // A partner held with its old key says why: DNS did not answer, or
        // its record does not give the new key (S42). One the list leaves out
        // is not connected, whatever its key was before (F14).
        const why = o && o.off ? { awayOrg: true } : o && o.blocked ? { unconfirmed: o.unconfirmed === 'down' ? 'down' : 'record' } : {};
        return { address, name: named(address) ? d.pins[address].name : address, domain, away: true, ...why };
      });
    const people = [...d.people, ...gone, ...away].map((p) => {
      const conv = d.convs[p.address] || [];
      // Nothing that comes while someone is blocked, such as a line that they
      // added a device, moves their conversation up the list (S32).
      const last = this.#blocked(p.address) ? conv.findLast((m) => m.dir !== 'system') : conv[conv.length - 1];
      return { address: p.address, name: p.name, org: orgName(p.domain), domain: p.domain, own: p.domain === this.me.domain,
        last: last ? (last.kind === 'file' ? '📎 ' + cleanFileName(last.file.name) : last.text) : '', lastOut: Boolean(last && last.dir === 'out'),
        lastAt: last ? last.at : 0, unread: this.#blocked(p.address) ? 0 : conv.filter((m) => m.dir === 'in' && !m.seen).length, blocked: this.#blocked(p.address),
        left: p.left || 0, leftOn: p.left ? day(p.left) : '', away: Boolean(p.away), awayOrg: Boolean(p.awayOrg), unconfirmed: p.unconfirmed || '' };
    });
    const convs = {};
    const now = this.#earliest();
    let earlier = 0;
    const open = view === undefined ? Object.entries(d.convs)
      : view && typeof view.open === 'string' && Array.isArray(own(d.convs, view.open)) ? [[view.open, d.convs[view.open]]] : [];
    for (const [a, all] of open) {
      const count = view === undefined ? all.length : Math.min(all.length, Number.isSafeInteger(view.count) && view.count > 0 ? view.count : SHOWN);
      earlier = all.length - count;
      const list = all.slice(earlier);
      // Why messages to this person wait is said once, under the newest. In
      // a removed app nothing waits for anyone.
      const waiting = !d.removed && this.#why.has(a) ? list.findLast((m) => m.dir === 'out' && m.status === 'waiting') : undefined;
      convs[a] = list.map((m) => ({ id: m.id, dir: m.dir, kind: m.kind, text: m.text, at: m.at, status: m.status, deliveredAt: m.deliveredAt, readAt: m.readAt,
        reason: m === waiting ? this.#why.get(a) : m.status === 'failed' && typeof m.reason === 'string' ? m.reason : undefined, gone: m.gone === true || undefined,
        file: m.file ? this.#shownFile(m, now) : undefined }));
    }
    return {
      joined: true, online: Boolean(this.online), outdated: this.outdated, removed: d.removed ? d.removed.text : '',
      // What stopped the last round, while the app is not connected, and how
      // far this computer's clock is from its server's (C101).
      trouble: !this.online && this.#trouble ? { ...this.#trouble } : null, clockOff: this.#clockOff(),
      // Until when conversations another of the person's computers made this
      // one hide are held; zero when none are.
      held: d.removed && d.held && !emptied(d) ? d.held.until : 0,
      unknown: d.unknown ? d.unknown.text : '',
      retention: RETENTION_DAYS.includes(d.retention) ? d.retention : 0,
      me: { address: this.me.address, name: this.me.name, org: this.me.orgName, domain: this.me.domain },
      people, convs, heldPartners: this.#heldPartners(),
      // How many older messages the open conversation has than those given;
      // whether there is any conversation at all; and whether this computer
      // keeps no more of what comes, as it holds as much as it can.
      earlier, talked: Object.values(d.convs).some((c) => Array.isArray(c) && c.length > 0), full: this.#full,
      // Devices added to this person's account since this computer joined,
      // or back on it after they were removed.
      added: (d.notices || []).filter((n) => n.kind === 'device-added').map((n) => ({ id: n.id, device: n.device, at: n.at, back: n.back === true })),
    };
  }
}
