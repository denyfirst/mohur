// The Mohur engine: everything the app does except drawing it. It holds the
// person's keys, talks only to their own organization's server, and uses
// libsignal unchanged for every message. It runs in Electron's main process
// and in plain Node for tests; the window only ever sees snapshot().
import crypto from 'node:crypto';
import { EventEmitter } from 'node:events';
import fs from 'node:fs/promises';
import path from 'node:path';
import * as Signal from '@signalapp/libsignal-client';
import { b64, unb64, sign, ContextSession, parseTXT, checkOrgDoc, checkCert, checkDeparture, day, parseAddress, domainOK } from './proto.mjs';
import { HttpError } from './net.mjs';
import { cleanFileName } from './files.mjs';
import { applyReceipt, batches } from './receipts.mjs';

const PREKEY_BATCH = 100;
const PREKEY_LOW = 20;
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
const DAY = 24 * 60 * 60 * 1000;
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
// The app gives its version to its own server, which asks an app too old for
// it to update. Nothing else learns it.
const APP_VERSION = /^(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})\.(0|[1-9]\d{0,3})$/;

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
  #pinned(a) {
    const pin = this.st.e.vault.data.pins[a.name()];
    return pin && pin.device === a.deviceId() ? pin.identityKey : null;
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
  async removePreKey(id) { delete this.st.s.prekeys[id]; }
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
  constructor(vault, net, { label = 'Computer', log = () => {}, appVersion, clock = Date.now } = {}) {
    super();
    if (appVersion !== undefined && !APP_VERSION.test(appVersion)) throw new Error('The app version must look like 0.1.0.');
    this.appVersion = appVersion;
    // clock dates the keys and decides when they are replaced; tests move it.
    this.clock = clock;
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
    // Messages from before the app counted unread ones are taken as read.
    const d = vault.data;
    if (d && !d.read) { d.read = {}; d.readFrom = Date.now(); }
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

  // ── Organization verification ──

  // verifyOrg finds an organization from its domain exactly as servers do:
  // the TXT record, a certificate for its server and its signed document must
  // all name the same key.
  async verifyOrg(domain) {
    let txt;
    try {
      txt = parseTXT(await this.net.txt('_mohur.' + domain), domain);
    } catch {
      throw new Error(`${domain} has no valid Mohur DNS record.`);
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
    const m = /^\s*([a-z0-9.-]+)\/([A-Za-z2-7 -]{16,64})\s*$/.exec(String(text || '').toLowerCase());
    if (!m || !domainOK(m[1])) throw new Error('That does not look like a Mohur invite. It looks like company.com/ABCD-EFGH-…');
    return { domain: m[1], code: m[2].replace(/[\s-]/g, '').toUpperCase() };
  }

  // previewInvite verifies the organization an invite is for, before joining.
  async previewInvite(text) {
    const { domain } = Engine.parseInvite(text);
    const doc = await this.verifyOrg(domain);
    return { domain: doc.domain, name: doc.name, server: doc.server };
  }

  async join(text) {
    if (this.joined) throw new Error('This app has already joined.');
    const { domain, code } = Engine.parseInvite(text);
    const doc = await this.verifyOrg(domain);

    const identity = Signal.PrivateKey.generate();
    const registrationId = crypto.randomInt(1, 16380);
    const auth = crypto.generateKeyPairSync('ed25519');
    const authRaw = auth.publicKey.export({ format: 'der', type: 'spki' }).subarray(12);
    this.vault.data = {
      v: 1,
      me: null,
      pending: { domain, server: doc.server, orgKey: doc.key, orgName: doc.name },
      signal: { sessions: {}, prekeys: {}, signed: {}, kyber: {}, kyberUsed: [], nextPreKey: 1 },
      identityPriv: b64(identity.serialize()),
      registrationId,
      authPriv: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })),
      pins: {},
      orgs: { [domain]: { name: doc.name, key: doc.key } },
      people: [],
      convs: {},
      read: {},
      outbox: [],
      notices: [],
    };
    await this.#makePair(identity, 1);
    const preKeys = await this.#newPreKeys();
    await this.vault.save();

    const res = await this.net.request('POST', `https://${doc.server}/api/v1/join`, {
      body: {
        invite: `${domain}/${code}`, label: this.label, identityKey: b64(identity.getPublicKey().serialize()), authKey: b64(authRaw),
        registrationId, ...(await this.#pair(1)), preKeys,
      },
      app: this.appVersion,
    });
    const cert = res.cert;
    if (!checkCert(cert, doc.key, domain) || cert.identityKey !== b64(identity.getPublicKey().serialize()) || cert.authKey !== b64(authRaw)) {
      throw new Error('The server returned a certificate that does not match this device.');
    }
    const d = this.vault.data;
    d.me = { address: cert.address, name: cert.name, device: cert.device, domain, server: doc.server, orgKey: doc.key, orgName: doc.name, cert,
      identity: d.identityPriv, registrationId, auth: d.authPriv, joined: Date.now() };
    delete d.pending; delete d.identityPriv; delete d.authPriv;
    d.pins[cert.address] = { device: cert.device, identityKey: cert.identityKey, issued: cert.issued, name: cert.name };
    await this.vault.save();
    this.changed();
    return { address: cert.address, name: cert.name, org: doc.name };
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

  async #newPreKeys() {
    const s = this.vault.data.signal;
    const out = [];
    for (let i = 0; i < PREKEY_BATCH; i++) {
      const id = s.nextPreKey++;
      const k = Signal.PrivateKey.generate();
      await this.prekeys.savePreKey(id, Signal.PreKeyRecord.new(id, k.getPublicKey(), k));
      out.push({ id, pub: b64(k.getPublicKey().serialize()) });
    }
    return out;
  }

  // ── Talking to our own server ──

  url(path) { return `https://${this.me.server}${path}`; }

  async signIn() {
    const me = this.me;
    const ch = await this.net.request('POST', this.url('/api/v1/session/challenge'), { body: { address: me.address, device: me.device } });
    const key = crypto.createPrivateKey({ key: unb64(me.auth), format: 'der', type: 'pkcs8' });
    const sig = sign(key, ContextSession, me.domain, me.address, String(me.device), ch.nonce);
    let res;
    try {
      res = await this.net.request('POST', this.url('/api/v1/session'), { body: { address: me.address, device: me.device, nonce: ch.nonce, sig }, app: this.appVersion });
    } catch (e) {
      // The server says this device was removed only once the device proved
      // its key. The app stops for good; the conversations stay readable.
      if (e instanceof HttpError && e.status === 410) {
        // The organization may have chosen that this app deletes what it holds.
        if (e.body.erase === true) this.#erase();
        this.vault.data.removed = { text: e.message, at: Date.now() };
        this.running = false;
        await this.vault.save();
        this.changed();
        await this.#sweepSent();
      }
      if (e instanceof HttpError && e.status === 426 && this.outdated !== e.message) {
        this.outdated = e.message;
        this.changed();
      }
      throw e;
    }
    this.token = res.token;
    if (this.outdated) {
      this.outdated = '';
      this.changed();
    }
  }

  async api(method, path, opts = {}) {
    // A removed app asks its server nothing more.
    if (this.vault.data.removed) throw new Error(this.vault.data.removed.text);
    if (!this.token) await this.signIn();
    try {
      return await this.net.request(method, this.url(path), { ...opts, token: this.token });
    } catch (e) {
      if (!(e instanceof HttpError) || e.status !== 401) throw e;
      this.token = null;
      await this.signIn();
      return this.net.request(method, this.url(path), { ...opts, token: this.token });
    }
  }

  // ── Trust ──

  // orgKey returns the verified key of a domain we may talk to, or null.
  orgKey(domain) {
    if (domain === this.me.domain) return this.me.orgKey;
    const o = this.vault.data.orgs[domain];
    return o && !o.blocked ? o.key : null;
  }

  // acceptCert pins a device the organization certified. A newer certificate
  // with another key means the person has a new device; it replaces the old
  // one and leaves a notice in the conversation. An older one is refused.
  acceptCert(cert) {
    let domain;
    try { ({ domain } = parseAddress(cert.address)); } catch { return 'rejected'; }
    const key = this.orgKey(domain);
    if (!key || !checkCert(cert, key, domain)) return 'rejected';
    const pins = this.vault.data.pins;
    const pin = pins[cert.address];
    if (pin && pin.device === cert.device && pin.identityKey === cert.identityKey) {
      pin.name = cert.name;
      return 'same';
    }
    // Someone who left keeps the device they had, for what they sent before;
    // their address is never given to anyone else, so nothing new is taken.
    if (this.#left(cert.address)) return 'rejected';
    if (pin && cert.issued < pin.issued) return 'rejected';
    pins[cert.address] = { device: cert.device, identityKey: cert.identityKey, issued: cert.issued, name: cert.name };
    if (pin) {
      for (const k of Object.keys(this.vault.data.signal.sessions)) {
        if (k.startsWith(cert.address + '.')) delete this.vault.data.signal.sessions[k];
      }
      this.#system(cert.address, `${cert.name} has a new device. It was confirmed by ${domain}.`);
      return 'changed';
    }
    return 'new';
  }

  #system(address, text) {
    const conv = (this.vault.data.convs[address] ||= []);
    conv.push({ id: newId(), dir: 'system', kind: 'notice', text, at: Date.now() });
  }

  // #erase deletes what this app holds, as a removed person's organization
  // chose: conversations, contacts and keys. Only who it was stays, to say
  // what happened.
  #erase() {
    const d = this.vault.data;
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
      read: {},
      outbox: [],
      notices: [],
    };
  }

  // #prune deletes messages older than the organization lets its apps keep
  // them, by when they reached this computer, with anything still waiting to
  // go out. It reports whether anything went.
  #prune(now = Date.now()) {
    const d = this.vault.data;
    if (!RETENTION_DAYS.includes(d.retention) || d.retention === 0) return false;
    const cutoff = now - d.retention * DAY;
    let gone = false;
    for (const [address, conv] of Object.entries(d.convs)) {
      const kept = conv.filter((m) => (m.dir === 'in' ? m.received || m.at : m.at) >= cutoff);
      if (kept.length === conv.length) continue;
      gone = true;
      if (kept.length) d.convs[address] = kept; else delete d.convs[address];
    }
    const outbox = d.outbox.filter((item) => typeof item.payload.at !== 'number' || item.payload.at >= cutoff);
    if (outbox.length !== d.outbox.length) { d.outbox = outbox; gone = true; }
    return gone;
  }

  // #tidy prunes and saves, if anything went.
  async #tidy() {
    await this.serial(async () => {
      if (this.#prune()) { await this.vault.save(); this.changed(); }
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
  #saveable(m, now = Date.now()) {
    if (m.kind !== 'file' || !m.file) return false;
    if (m.dir === 'out' && !m.file.local) return false;
    return (m.dir === 'in' ? m.received || m.at : m.at) >= now - FILE_DAYS * DAY;
  }

  // #sweepSent deletes every copy whose message is gone or too old, and
  // anything else left in the folder.
  async #sweepSent() {
    const dir = this.#sentDir();
    if (!dir) return;
    let names;
    try { names = await fs.readdir(dir); } catch { return; }
    const keep = new Set();
    for (const conv of Object.values(this.vault.data.convs || {})) {
      for (const m of conv) if (m.dir === 'out' && this.#saveable(m)) keep.add(m.id);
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
    const o = this.vault.data.orgs[domain];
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
    if (this.vault.data.removed) throw new Error(this.vault.data.removed.text);
    if (this.#blocked(address)) throw new Error('You blocked this person. Unblock them to write.');
    if (this.#left(address)) {
      const l = this.vault.data.left[address];
      throw new Error(`${l.name} left ${this.#orgName(parseAddress(address).domain)} on ${day(l.at)}. You can still read your conversation.`);
    }
  }

  // syncContacts reads the directory from our server. Partner keys it reports
  // are checked against each partner's own DNS record, so our own server
  // cannot quietly swap a partner's key.
  async syncContacts(fresh = false) {
    const res = await this.api('GET', '/api/v1/contacts' + (fresh ? '?fresh=1' : ''));
    const d = this.vault.data;
    for (const o of res.orgs) {
      if (o.domain === this.me.domain) {
        if (o.key !== this.me.orgKey) throw new Error('Your organization\'s key changed. Ask your admin.');
        continue;
      }
      const known = d.orgs[o.domain];
      let dnsKey = null;
      try { dnsKey = parseTXT(await this.net.txt('_mohur.' + o.domain), o.domain).key; } catch { /* DNS unreachable from here */ }
      const blocked = dnsKey ? dnsKey !== o.key : Boolean(known && known.key !== o.key);
      d.orgs[o.domain] = { name: o.name, key: blocked && known ? known.key : o.key, blocked };
      if (blocked) this.log(`partner ${o.domain} blocked: its key does not match its DNS record`);
    }
    const people = [];
    for (const p of res.people) {
      if (p.address === this.me.address || this.#left(p.address)) continue;
      const cert = p.devices[0];
      if (!cert || cert.address !== p.address || this.acceptCert(cert) === 'rejected') continue;
      people.push({ address: p.address, name: p.name, domain: parseAddress(p.address).domain });
    }
    d.people = people;
    for (const dep of Array.isArray(res.left) ? res.left.slice(0, 2000) : []) this.#acceptDeparture(dep);
    // The organization's choice of how long to keep messages applies at once.
    if (RETENTION_DAYS.includes(res.retention)) d.retention = res.retention;
    const pruned = this.#prune();
    // The server's directory version as of this list; a newer one in the
    // mail means people or partners changed, and the list is read again.
    this.directory = res.directory;
    this.directoryChanged = false;
    this.syncedAt = Date.now();
    await this.vault.save();
    this.changed();
    if (pruned) await this.#sweepSent();
  }

  // refreshIfStale reads the contacts again when they are older than maxAge.
  // The window calls it whenever it comes to the front, so a change that was
  // somehow missed shows up without anyone asking.
  refreshIfStale(maxAge = 15000) {
    if (!this.joined || Date.now() - (this.syncedAt || 0) < maxAge) return Promise.resolve(false);
    return this.serial(() => this.syncContacts()).then(() => true);
  }

  // ── Blocking and reporting ──

  #blocked(address) {
    const b = this.vault.data.blocked;
    return Boolean(b && Object.hasOwn(b, address));
  }

  #person(address) {
    if (typeof address !== 'string' || address.length > 300) throw new Error('Choose someone from your list.');
    parseAddress(address);
    if (address === this.me.address) throw new Error('That is you.');
  }

  // block stops showing a person's messages on this computer. Their
  // messages are still opened, so the conversation keys stay in step, but
  // they are not kept and get no delivery receipt. They are not told.
  block(address) {
    return this.serial(async () => {
      this.#person(address);
      (this.vault.data.blocked ||= {})[address] = Date.now();
      await this.vault.save();
      this.changed();
    });
  }

  unblock(address) {
    return this.serial(async () => {
      this.#person(address);
      if (this.vault.data.blocked) delete this.vault.data.blocked[address];
      await this.vault.save();
      this.changed();
    });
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

  // ── Read and unread ──

  #readMark(address) {
    const d = this.vault.data;
    return (d.read && Object.hasOwn(d.read, address) && d.read[address]) || d.readFrom || 0;
  }

  #unread(address, conv) {
    const mark = this.#readMark(address);
    return conv.filter((m) => m.dir === 'in' && (m.received || m.at || 0) > mark).length;
  }

  // markRead records that a conversation was seen up to its newest message
  // from the other side, and tells the other person's app which messages
  // were seen, and when: never someone blocked or gone, and not from an app
  // its organization removed.
  markRead(address) {
    return this.serial(async () => {
      const d = this.vault.data;
      if (!this.joined || !Object.hasOwn(d.convs, address) || !Array.isArray(d.convs[address])) return false;
      const mark = this.#readMark(address);
      const newest = d.convs[address].reduce((t, m) => (m.dir === 'in' ? Math.max(t, m.received || m.at || 0) : t), 0);
      if (newest <= mark) return false;
      const seen = d.convs[address].filter((m) => m.dir === 'in' && (m.received || m.at || 0) > mark).map((m) => m.id);
      (d.read ||= {})[address] = newest;
      await this.vault.save();
      this.changed();
      if (!d.removed && !this.#blocked(address) && !this.#left(address)) {
        const at = Date.now();
        for (const ids of batches(seen)) {
          await this.#sendPayload(address, { v: 1, kind: 'read', id: newId(), ids, at }).catch((e) => this.log('read receipt not sent: ' + e.message));
        }
      }
      return true;
    });
  }

  // ── Sending ──

  async #ensureSession(address) {
    const pin = this.vault.data.pins[address];
    const kept = pin && this.vault.data.signal.sessions[`${address}.${pin.device}`];
    // A session nobody answered is given up after 30 days, so no message names
    // a signed prekey its owner may have deleted; the next one starts afresh.
    if (kept && Signal.SessionRecord.deserialize(unb64(kept)).hasCurrentState(new Date(this.clock()))) return pin;
    const { domain } = parseAddress(address);
    if (!this.orgKey(domain)) throw new Error('Your organization is not connected with ' + domain + '.');
    const res = await this.api('GET', '/api/v1/keys?address=' + encodeURIComponent(address));
    const b = res.bundles[0];
    if (!b || b.cert.address !== address || this.acceptCert(b.cert) === 'rejected') throw new Error('That person\'s device could not be verified.');
    const bundle = Signal.PreKeyBundle.new(b.registrationId, b.cert.device,
      b.preKey ? b.preKey.id : null, b.preKey ? Signal.PublicKey.deserialize(unb64(b.preKey.pub)) : null,
      b.signedPreKey.id, Signal.PublicKey.deserialize(unb64(b.signedPreKey.pub)), unb64(b.signedPreKey.sig),
      Signal.PublicKey.deserialize(unb64(b.cert.identityKey)),
      b.kyberPreKey.id, Signal.KEMPublicKey.deserialize(unb64(b.kyberPreKey.pub)), unb64(b.kyberPreKey.sig));
    await Signal.processPreKeyBundle(bundle, Signal.ProtocolAddress.new(address, b.cert.device), this.#self(), this.sessions, this.identity,
      new Date(this.clock()));
    return this.vault.data.pins[address];
  }

  #self() { return Signal.ProtocolAddress.new(this.me.address, this.me.device); }

  async #encrypt(address, payload) {
    const pin = await this.#ensureSession(address);
    const remote = Signal.ProtocolAddress.new(address, pin.device);
    const ct = await Signal.signalEncrypt(pad(Buffer.from(JSON.stringify(payload))), remote, this.#self(), this.sessions, this.identity,
      new Date(this.clock()));
    return { to: address, toDevice: pin.device, type: ct.type(), body: b64(ct.serialize()) };
  }

  // #deliver encrypts and sends one payload; it keeps it in the outbox when
  // the server or the partner cannot be reached, and tries again later.
  async #deliver(item) {
    const env = await this.#encrypt(item.to, item.payload);
    if (item.blobs) env.blobs = item.blobs;
    await this.vault.save();
    await this.api('POST', '/api/v1/send', { body: { envelopes: [env] } });
  }

  async #sendPayload(to, payload, blobs) {
    const item = { to, payload, blobs };
    try {
      await this.#deliver(item);
      // The server takes mail again: what waits in the outbox goes next.
      this.#retryAt = 0;
      return 'sent';
    } catch (e) {
      if (e instanceof HttpError && e.status !== 502 && e.status !== 503) throw e;
      this.vault.data.outbox.push(item);
      await this.vault.save();
      return 'waiting';
    }
  }

  // #settle records how a send ended. A refusal (such as an admin's choice
  // that this person may not write there) leaves the message as not sent,
  // not as sending forever, and the window shows the reason.
  async #settle(msg, sending) {
    try {
      msg.status = await sending;
    } catch (e) {
      msg.status = 'failed';
      throw e;
    } finally {
      await this.vault.save();
      this.changed();
    }
  }

  sendText(to, text) {
    return this.serial(async () => {
      this.#canWrite(to);
      text = String(text || '').trim();
      if (!text || text.length > 20000) throw new Error('Messages can be up to 20,000 characters.');
      const msg = { id: newId(), dir: 'out', kind: 'text', text, at: Date.now(), status: 'sending' };
      this.#store(to, msg);
      await this.#settle(msg, this.#sendPayload(to, { v: 1, kind: 'text', id: msg.id, text, at: msg.at }));
      return msg.id;
    });
  }

  sendFile(to, { name, type, data }) {
    return this.serial(async () => {
      this.#canWrite(to);
      if (!Buffer.isBuffer(data) || data.length > MAX_FILE) throw new Error('Files can be up to 100 MB.');
      const key = crypto.randomBytes(32);
      const iv = crypto.randomBytes(12);
      const c = crypto.createCipheriv('aes-256-gcm', key, iv);
      c.setAAD(FILE_AAD);
      const sealed = Buffer.concat([c.update(data), c.final(), c.getAuthTag()]);
      const sha256 = b64(crypto.createHash('sha256').update(sealed).digest());
      const { id: blob } = await this.api('POST', '/api/v1/blobs?to=' + encodeURIComponent(to), { body: sealed, timeout: 10 * 60000 });
      if (typeof blob !== 'string' || !ID.test(blob)) throw new Error('Your server did not take the file.');
      const file = { blob, name: String(name).slice(0, 255), type: String(type || 'application/octet-stream').slice(0, 127), size: data.length, key: b64(key), iv: b64(iv), sha256 };
      const id = newId();
      let msg;
      this.#sending.add(id);
      try {
        // Whether a copy was kept is this app's own business; the payload
        // below carries the file without it.
        const local = await this.#keepSent(id, sealed);
        msg = { id, dir: 'out', kind: 'file', file: { ...file, local }, at: Date.now(), status: 'sending' };
        this.#store(to, msg);
      } finally {
        this.#sending.delete(id);
      }
      await this.#settle(msg, this.#sendPayload(to, { v: 1, kind: 'file', id: msg.id, file, at: msg.at }, [blob]));
      return msg.id;
    });
  }

  // openFile fetches a file, checks it and returns its bytes: a received one
  // from our server, a sent one from the copy this app kept.
  openFile(address, msgId) {
    return this.serial(async () => {
      const msg = (this.vault.data.convs[address] || []).find((m) => m.id === msgId && m.kind === 'file');
      if (!msg) throw new Error('That file is not in this conversation.');
      const f = msg.file;
      if (!this.#saveable(msg)) throw new Error('That file is no longer available.');
      let sealed;
      if (msg.dir === 'out') {
        const file = this.#sentPath(msg.id);
        try { sealed = file && await fs.readFile(file); } catch { sealed = null; }
        if (!sealed) throw new Error('That file is no longer available.');
      } else {
        sealed = await this.api('GET', '/api/v1/blobs/' + encodeURIComponent(f.blob), { raw: true, timeout: 10 * 60000, limit: MAX_FILE + 64 });
      }
      if (b64(crypto.createHash('sha256').update(sealed).digest()) !== f.sha256) {
        throw new Error(msg.dir === 'out' ? 'The copy of this file was changed and was not opened.' : 'The file was changed on the way and was not opened.');
      }
      const d = crypto.createDecipheriv('aes-256-gcm', unb64(f.key), unb64(f.iv));
      d.setAAD(FILE_AAD);
      d.setAuthTag(sealed.subarray(sealed.length - 16));
      const data = Buffer.concat([d.update(sealed.subarray(0, sealed.length - 16)), d.final()]);
      return { name: cleanFileName(f.name), type: f.type, data };
    });
  }

  #retryAt = 0;
  #retryWait = 0;

  // flushOutbox sends what waits in the outbox, oldest first, once the wait
  // after the last failed try is over. A message the server refuses is marked
  // not sent, and the rest go on.
  async flushOutbox() {
    return this.serial(async () => {
      const box = this.vault.data.outbox;
      if (!box.length || this.clock() < this.#retryAt) return;
      while (box.length) {
        let sent = true;
        try {
          await this.#deliver(box[0]);
        } catch (e) {
          if (!(e instanceof HttpError) || e.status === 502 || e.status === 503) {
            this.#retryWait = Math.min(Math.max(RETRY_FIRST, 2 * this.#retryWait), RETRY_MOST);
            this.#retryAt = this.clock() + this.#retryWait;
            return;
          }
          sent = false;
        }
        this.#retryWait = 0;
        const item = box.shift();
        if (sent) this.#markSent(item);
        else this.#markFailed(item);
        await this.vault.save();
        this.changed();
      }
    });
  }

  #markSent(item) {
    const m = (this.vault.data.convs[item.to] || []).find((x) => x.id === item.payload.id);
    if (m && m.status !== 'delivered' && m.status !== 'read') m.status = 'sent';
  }
  #markFailed(item) {
    const m = (this.vault.data.convs[item.to] || []).find((x) => x.id === item.payload.id);
    if (m) m.status = 'failed';
  }

  #store(address, msg) {
    const conv = (this.vault.data.convs[address] ||= []);
    if (msg.dir === 'in' && conv.some((m) => m.dir === 'in' && m.id === msg.id)) return false;
    conv.push(msg);
    return true;
  }

  // ── Receiving ──

  async #open(env) {
    const { domain } = parseAddress(env.from);
    if (!this.orgKey(domain) || !this.vault.data.pins[env.from]) await this.syncContacts(true).catch(() => {});
    if (env.fromCert.address !== env.from || env.fromCert.device !== env.fromDevice || this.acceptCert(env.fromCert) === 'rejected') {
      throw new Error('sender not verified');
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
    return JSON.parse(unpad(Buffer.from(plain)).toString('utf8'));
  }

  async #receive(envs) {
    const receipts = {};
    const arrived = Date.now();
    for (const env of envs) {
      try {
        const p = await this.#open(env);
        if (p.v !== 1 || typeof p.id !== 'string') throw new Error('unknown payload');
        // Opened so the keys stay in step; nothing from a blocked person is kept or answered.
        if (this.#blocked(env.from)) continue;
        if (p.kind === 'text' && typeof p.text === 'string') {
          if (this.#store(env.from, { id: p.id, dir: 'in', kind: 'text', text: p.text.slice(0, 20000), at: p.at || Date.now(), received: Date.now() })) {
            (receipts[env.from] ||= []).push(p.id);
          }
        } else if (p.kind === 'file' && p.file && env.blobs && env.blobs.includes(p.file.blob)) {
          const f = p.file;
          const file = { blob: f.blob, name: String(f.name).slice(0, 255), type: String(f.type).slice(0, 127), size: Number(f.size), key: f.key, iv: f.iv, sha256: f.sha256 };
          if (this.#store(env.from, { id: p.id, dir: 'in', kind: 'file', file, at: p.at || Date.now(), received: Date.now() })) {
            (receipts[env.from] ||= []).push(p.id);
          }
        } else if (p.kind === 'receipt' || p.kind === 'read') {
          applyReceipt(this.vault.data.convs[env.from], p.kind === 'read' ? 'read' : 'delivered', p.ids, p.at, Date.now());
        }
      } catch (e) {
        if (e && e.code === Signal.ErrorCode.DuplicatedMessage) continue;
        this.log(`a message from ${env.from} could not be opened: ${e.message}`);
        if (/^[a-z0-9._-]+@[a-z0-9.-]+$/.test(env.from || '')) this.#system(env.from, 'A message could not be opened and was dropped.');
      }
    }
    // State first, then acknowledge: a crash in between means the server sends
    // the message again and libsignal reports it as a duplicate.
    await this.vault.save();
    await this.api('POST', '/api/v1/inbox/ack', { body: { ids: envs.map((e) => e.id) } });
    this.changed();
    for (const [to, ids] of Object.entries(receipts)) {
      if (this.#left(to)) continue;
      for (const batch of batches(ids)) {
        await this.#sendPayload(to, { v: 1, kind: 'receipt', id: newId(), ids: batch, at: arrived }).catch((e) => this.log('receipt not sent: ' + e.message));
      }
    }
    await this.vault.save();
  }

  // pollOnce fetches and opens waiting messages; wait makes it a long poll.
  pollOnce(wait = false) {
    return this.api('GET', '/api/v1/inbox' + (wait ? '?wait=1' : ''), { timeout: 45000 }).then((res) => {
      if (res.directory !== undefined && this.directory !== undefined && res.directory !== this.directory) this.directoryChanged = true;
      if (!res.envelopes.length) return 0;
      return this.serial(() => this.#receive(res.envelopes)).then(() => res.envelopes.length);
    });
  }

  // refreshKeys tops up the one-time prekeys on the server and replaces the
  // signed pair when it is due. The loop calls it every minute.
  async refreshKeys() {
    const held = await this.api('GET', '/api/v1/prekeys');
    await this.serial(async () => {
      if (held.count < PREKEY_LOW) {
        const preKeys = await this.#newPreKeys();
        await this.vault.save();
        await this.api('POST', '/api/v1/prekeys', { body: { preKeys } });
      }
      await this.#rotate(held);
    });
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
    if (id === undefined && now - (await this.signed.getSignedPreKey(current)).timestamp() >= ROTATE_EVERY) {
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
    // What the organization no longer keeps goes first, and every ten minutes
    // after, even while the server cannot be reached or once this app was
    // removed.
    const tidy = () => this.#tidy().catch((e) => this.log('old messages stay for now: ' + e.message));
    if (!this.pruner) {
      this.pruner = setInterval(tidy, 10 * 60000);
      this.pruner.unref?.();
    }
    await tidy();
    if (this.vault.data.removed) return;
    this.running = true;
    this.online = false;
    const loop = async () => {
      let lastSync = 0;
      while (this.running) {
        try {
          if (this.directoryChanged || Date.now() - lastSync > 60000) {
            await this.serial(() => this.syncContacts());
            await this.refreshKeys();
            lastSync = Date.now();
          }
          // Nothing is sent while the server cannot be reached, so no
          // message is encrypted again for nothing. Once it answers, what
          // waits in the outbox goes at once.
          if (!this.online) {
            await this.pollOnce();
            this.#retryAt = 0;
          }
          await this.flushOutbox();
          if (!this.online) { this.online = true; this.changed(); }
          await this.pollOnce(true);
        } catch (e) {
          if (this.online) { this.online = false; this.changed(); }
          this.log('connection problem: ' + e.message);
          // An app the server is too old for asks again only now and then.
          await new Promise((r) => setTimeout(r, this.outdated ? 60000 : 5000));
        }
      }
    };
    this.loop = loop();
  }

  async stop() {
    this.running = false;
    clearInterval(this.pruner);
    this.pruner = null;
  }

  // ── What the window sees ──

  snapshot() {
    if (!this.joined) return { joined: false };
    const d = this.vault.data;
    const orgName = (domain) => (domain === this.me.domain ? this.me.orgName : d.orgs[domain] ? d.orgs[domain].name : domain);
    // People who left stay listed while there is a conversation with them,
    // to be read, not written to.
    const listed = new Set(d.people.map((p) => p.address));
    const gone = Object.entries(d.left || {}).filter(([a]) => !listed.has(a) && Array.isArray(d.convs[a]) && d.convs[a].length > 0)
      .map(([address, l]) => ({ address, name: l.name, domain: parseAddress(address).domain, left: l.at }));
    const people = [...d.people, ...gone].map((p) => {
      const conv = d.convs[p.address] || [];
      const last = conv[conv.length - 1];
      return { address: p.address, name: p.name, org: orgName(p.domain), domain: p.domain, own: p.domain === this.me.domain,
        last: last ? (last.kind === 'file' ? '📎 ' + cleanFileName(last.file.name) : last.text) : '', lastOut: Boolean(last && last.dir === 'out'),
        lastAt: last ? last.at : 0, unread: this.#blocked(p.address) ? 0 : this.#unread(p.address, conv), blocked: this.#blocked(p.address),
        left: p.left || 0, leftOn: p.left ? day(p.left) : '' };
    });
    const convs = {};
    const now = Date.now();
    for (const [a, list] of Object.entries(d.convs)) {
      convs[a] = list.map((m) => ({ id: m.id, dir: m.dir, kind: m.kind, text: m.text, at: m.at, status: m.status, deliveredAt: m.deliveredAt, readAt: m.readAt,
        file: m.file ? { name: cleanFileName(m.file.name), size: m.file.size, type: m.file.type, saveable: this.#saveable(m, now) } : undefined }));
    }
    return {
      joined: true, online: Boolean(this.online), outdated: this.outdated, removed: d.removed ? d.removed.text : '',
      retention: RETENTION_DAYS.includes(d.retention) ? d.retention : 0,
      me: { address: this.me.address, name: this.me.name, org: this.me.orgName, domain: this.me.domain },
      people, convs,
      partners: Object.entries(d.orgs).filter(([k]) => k !== this.me.domain).map(([domain, o]) => ({ domain, name: o.name, blocked: Boolean(o.blocked) })),
    };
  }
}
