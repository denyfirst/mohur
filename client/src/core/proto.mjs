// The values the app exchanges with Mohur servers, and the one signing format
// they share with the Go server (internal/proto): a context label and fields,
// each a 4-byte big-endian length and its bytes.
import crypto from 'node:crypto';

export const ContextOrg = 'mohur/org/v1';
export const ContextDevice = 'mohur/device/v1';
export const ContextSession = 'mohur/session/v1';
export const ContextLeft = 'mohur/left/v1';
// ContextLink signs a person's approval of a computer they add, with the
// sign-in key of the device that approves it.
export const ContextLink = 'mohur/link/v1';
// ContextRemove signs that one of a person's devices removes one of them.
export const ContextRemove = 'mohur/remove/v1';
// ContextLinkNumber names the number both computers show while one is added.
const ContextLinkNumber = 'mohur/link-number/v1';

export const b64 = (buf) => Buffer.from(buf).toString('base64url');

export function unb64(s) {
  if (typeof s !== 'string' || !/^[A-Za-z0-9_-]*$/.test(s)) throw new Error('invalid base64url');
  const b = Buffer.from(s, 'base64url');
  if (b64(b) !== s) throw new Error('invalid base64url');
  return b;
}

function signedBytes(context, ...fields) {
  const parts = [];
  for (const f of [context, ...fields]) {
    const b = Buffer.from(String(f), 'utf8');
    const len = Buffer.alloc(4);
    len.writeUInt32BE(b.length);
    parts.push(len, b);
  }
  return Buffer.concat(parts);
}

const ED25519_SPKI = Buffer.from('302a300506032b6570032100', 'hex');

function ed25519Public(raw) {
  const b = typeof raw === 'string' ? unb64(raw) : raw;
  if (b.length !== 32) throw new Error('invalid Ed25519 key');
  return crypto.createPublicKey({ key: Buffer.concat([ED25519_SPKI, b]), format: 'der', type: 'spki' });
}

export function verify(publicRaw, sig, context, ...fields) {
  try {
    const s = unb64(sig);
    return s.length === 64 && crypto.verify(null, signedBytes(context, ...fields), ed25519Public(publicRaw), s);
  } catch {
    return false;
  }
}

export function sign(privateKey, context, ...fields) {
  return b64(crypto.sign(null, signedBytes(context, ...fields), privateKey));
}

const label = /^(?!-)[a-z0-9-]{1,63}(?<!-)$/;

// domainOK mirrors proto.Domain for a name in its lowercase ASCII form. One
// whose last label is a number is refused: a URL takes it for an IPv4 address.
export function domainOK(d) {
  return typeof d === 'string' && d.length <= 253 && d.includes('.') && d.split('.').every((l) => label.test(l)) &&
    !/\.(?:[0-9]+|0x[0-9a-f]*)$/.test(d);
}

export function parseAddress(a) {
  const m = /^([a-z0-9][a-z0-9._-]{0,31})@(.+)$/.exec(a || '');
  if (!m || !domainOK(m[2])) throw new Error('invalid address');
  return { user: m[1], domain: m[2] };
}

// serverOK mirrors proto.ServerName: the host is the domain or under it.
function serverOK(server, domain) {
  const m = /^([a-z0-9.-]+)(?::([0-9]{1,5}))?$/.exec(server || '');
  if (!m || !domainOK(m[1])) return false;
  if (m[2] !== undefined && (Number(m[2]) < 1 || Number(m[2]) > 65535 || String(Number(m[2])) !== m[2])) return false;
  return m[1] === domain || m[1].endsWith('.' + domain);
}

// mohurRecords mirrors proto.MohurRecords: the TXT records that are Mohur's,
// those that start v=mohur1. A name may hold other TXT records too.
function mohurRecords(records) {
  return records.filter((r) => r === 'v=mohur1' || r.startsWith('v=mohur1 '));
}

// The characters Go's strings.Fields splits a record on (unicode.IsSpace):
// not quite JavaScript's \s, which also takes U+FEFF and leaves out U+0085.
const SPACE = /[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+/;

// parseTXT mirrors proto.ParseTXT, so a record the server reads as right the
// app reads the same (C159): fields split on any run of space, each a name
// and what follows its first '='; a name twice is refused, and one the
// record does not need, even an empty one, is let be, so the record can grow.
export function parseTXT(records, domain) {
  const found = mohurRecords(records);
  if (found.length !== 1) throw new Error('no single Mohur record');
  const out = new Map();
  for (const f of found[0].split(SPACE).filter(Boolean).slice(1)) {
    const i = f.indexOf('=');
    if (i < 0 || out.has(f.slice(0, i))) throw new Error('bad record');
    out.set(f.slice(0, i), f.slice(i + 1));
  }
  const server = out.get('server');
  const key = out.get('key');
  if (!serverOK(server, domain)) throw new Error('server not under the domain');
  if (unb64(key || '').length !== 32) throw new Error('bad key');
  return { server, key };
}

// TXTError is a domain's _mohur records that give no key, and why, as
// servers tell them apart: 'none' (no record), 'many' (more than one) or
// 'bad' (one that cannot be read).
export class TXTError extends Error {
  constructor(why) {
    super(`Mohur DNS record: ${why}`);
    this.why = why;
  }
}

// readTXT reads a domain's _mohur records as discover.TXTAt does: a value
// with v=mohur1 inside but not at its start is the record pasted with
// something around it, such as quotes.
export function readTXT(records, domain) {
  if (!Array.isArray(records) || !records.every((r) => typeof r === 'string')) throw new TXTError('bad');
  const found = mohurRecords(records);
  if (found.length > 1) throw new TXTError('many');
  if (!found.length) throw new TXTError(records.some((r) => r.includes('v=mohur1')) ? 'bad' : 'none');
  try {
    return parseTXT(found, domain);
  } catch {
    throw new TXTError('bad');
  }
}

export function checkOrgDoc(d) {
  if (!d || d.v !== 1 || !domainOK(d.domain) || !serverOK(d.server, d.domain) || typeof d.name !== 'string' || !d.name) return false;
  return verify(d.key, d.sig, ContextOrg, d.domain, d.name, d.server, d.key);
}

// The Signal library takes device numbers from 1 to 127.
export const MAX_DEVICE_ID = 127;

export function checkCert(c, orgKey, domain) {
  try {
    const { domain: d } = parseAddress(c.address);
    if (d !== domain || !Number.isInteger(c.device) || c.device < 1 || c.device > MAX_DEVICE_ID) return false;
    const ik = unb64(c.identityKey);
    if (ik.length !== 33 || ik[0] !== 5 || unb64(c.authKey).length !== 32) return false;
    return verify(orgKey, c.sig, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued));
  } catch {
    return false;
  }
}

// checkDeparture mirrors proto.Departure.Check: an organization's signed
// statement that someone at its domain left.
export function checkDeparture(d, orgKey, domain) {
  try {
    if (!d || typeof d.name !== 'string' || !d.name || d.name.length > 200 || !Number.isSafeInteger(d.left) || d.left <= 0) return false;
    if (parseAddress(d.address).domain !== domain) return false;
    return verify(orgKey, d.sig, ContextLeft, d.address, d.name, String(d.left));
  } catch {
    return false;
  }
}

// linkNumber is the six-digit number a link code and the keys sent with it
// give, worked out the same way on both computers. Someone who overheard the
// code and spent it first sent other keys, and the numbers differ; the real
// new computer is then refused. Both keys are public halves, the identity key
// and the sign-in key the certificate will name: nothing secret is hashed.
export function linkNumber(code, identityKey, authKey) {
  const h = crypto.createHash('sha256').update(signedBytes(ContextLinkNumber, code, identityKey, authKey)).digest();
  return String(h.readUInt32BE(0) % 1000000).padStart(6, '0');
}

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];

// day says a date as the server does, such as 3 December 2026.
export function day(ms) {
  const d = new Date(ms);
  return `${d.getUTCDate()} ${MONTHS[d.getUTCMonth()]} ${d.getUTCFullYear()}`;
}
