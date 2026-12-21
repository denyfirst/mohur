// A small organization for tests: every device in it is an app with real
// libsignal keys, and the server between them is played here.
import crypto from 'node:crypto';
import * as Signal from '@signalapp/libsignal-client';
import { Engine } from '../src/core/engine.mjs';
import { b64, unb64, sign, ContextDevice } from '../src/core/proto.mjs';

const pair = crypto.generateKeyPairSync('ed25519');
export const alpha = { key: b64(pair.publicKey.export({ format: 'der', type: 'spki' }).subarray(12)), privateKey: pair.privateKey };
export const aylin = 'aylin@alpha.example';
export const nigar = 'nigar@alpha.example';
export const names = { [aylin]: 'Aylin Məmmədova', [nigar]: 'Nigar Quliyeva' };
export const MIN = 60000;
export const DAY = 24 * 60 * MIN;

// world is a server with Aylin's device 1 and Nigar's devices 1 and 2. listed
// is the directory, by address; s.add makes one more device, listed or not,
// certified as issued then (in seconds; a small number by default).
// What is sent waits in the box of the device it is for. A device's clock is
// s.now unless it has its own, in now. The server gives the time, s.date, with
// its answers once that is set.
export function world(now = Date.now()) {
  const s = { now, date: undefined, retention: 0, listed: {}, devices: {}, box: {}, left: [] };
  s.add = (address, id, listed = true, issued = 1000 + id) => {
    const d = device(s, address, id, issued);
    s.devices[`${address}.${id}`] = d;
    s.box[`${address}.${id}`] = [];
    if (listed) s.listed[address] = [...(s.listed[address] || []), id];
    return d;
  };
  s.A = s.add(aylin, 1);
  s.N1 = s.add(nigar, 1);
  s.N2 = s.add(nigar, 2);
  return s;
}

// device is one of someone's devices: an app joined with real keys. Its sends
// go to w.refuse first, which may throw the server's refusal.
function device(s, address, id, issued) {
  const identity = Signal.PrivateKey.generate();
  const c = { address, name: names[address], device: id, identityKey: b64(identity.getPublicKey().serialize()), authKey: b64(crypto.randomBytes(32)), issued };
  const cert = { ...c, sig: sign(alpha.privateKey, ContextDevice, c.address, c.name, String(c.device), c.identityKey, c.authKey, String(c.issued)) };
  const auth = crypto.generateKeyPairSync('ed25519');
  const spk = Signal.PrivateKey.generate();
  const kem = Signal.KEMKeyPair.generate();
  const spkSig = identity.sign(spk.getPublicKey().serialize());
  const kemSig = identity.sign(kem.getPublicKey().serialize());
  const w = { cert, sends: [], reads: 0, bad: false, refuse: () => {}, logged: [] };
  w.bundle = () => ({ cert, registrationId: 5, signedPreKey: { id: 1, pub: b64(spk.getPublicKey().serialize()), sig: w.bad ? 'AA' : b64(spkSig) },
    kyberPreKey: { id: 1, pub: b64(kem.getPublicKey().serialize()), sig: b64(kemSig) } });
  const data = {
    v: 1, retention: 0, orgs: {}, people: [], notices: [], outbox: [], convs: {},
    signal: { sessions: {}, prekeys: {}, kyberUsed: [], nextPreKey: 1,
      signed: { 1: b64(Signal.SignedPreKeyRecord.new(1, s.now, spk.getPublicKey(), spk, spkSig).serialize()) },
      kyber: { 1: b64(Signal.KyberPreKeyRecord.new(1, s.now, kem, kemSig).serialize()) } },
    pins: { [address]: { name: c.name, devices: { [id]: { identityKey: c.identityKey, issued: c.issued } }, gone: {} } },
    me: { address, name: c.name, device: id, domain: 'alpha.example', server: 'mohur.alpha.example', orgKey: alpha.key, orgName: 'Alpha LLC',
      cert, auth: b64(auth.privateKey.export({ format: 'der', type: 'pkcs8' })), identity: b64(identity.serialize()), registrationId: 5 },
  };
  const request = async (method, url, opts = {}) => {
    const u = new URL(url);
    if (s.date !== undefined) opts.dated(s.date);
    switch (u.pathname) {
      case '/api/v1/session/challenge': return { nonce: 'n' };
      case '/api/v1/session': return { token: 't' };
      case '/api/v1/contacts':
        w.reads++;
        return { orgs: [{ domain: 'alpha.example', name: 'Alpha LLC', key: alpha.key }], left: s.left, directory: 1, retention: s.retention,
          people: Object.entries(s.listed).filter(([a]) => !s.left.some((l) => l.address === a))
            .map(([a, ids]) => ({ address: a, name: names[a], devices: ids.map((n) => s.devices[`${a}.${n}`].cert) })) };
      case '/api/v1/keys': {
        const a = u.searchParams.get('address');
        const named = u.searchParams.getAll('device').map(Number);
        return { bundles: s.listed[a].filter((n) => !named.length || named.includes(n)).map((n) => s.devices[`${a}.${n}`].bundle()) };
      }
      case '/api/v1/send':
        w.sends.push({ every: u.searchParams.getAll('every'), without: u.searchParams.getAll('without'), to: opts.body.envelopes.map((e) => `${e.to.split('@')[0]}.${e.toDevice}`) });
        w.refuse(w.sends.length);
        for (const e of opts.body.envelopes) {
          s.box[`${e.to}.${e.toDevice}`].push({ id: crypto.randomUUID(), from: address, fromDevice: id, fromCert: cert, type: e.type, body: e.body, blobs: e.blobs });
        }
        return { ids: [] };
      case '/api/v1/blobs': return { id: 'B'.repeat(22) };
      case '/api/v1/inbox': return { envelopes: s.box[`${address}.${id}`].splice(0) };
      case '/api/v1/inbox/ack': return {};
    }
    throw new Error('not asked here: ' + u.pathname);
  };
  w.e = new Engine({ data, save: async () => {} }, { txt: async () => { throw new Error('no DNS here'); }, request },
    { appVersion: '0.2.0', log: (line) => w.logged.push(line), clock: () => w.now ?? s.now, ticks: () => s.now });
  w.conv = (a) => w.e.snapshot().convs[a] || [];
  w.texts = (a) => w.conv(a).map((m) => (m.dir === 'system' ? m.text : `${m.dir}${m.gone ? ' (gone)' : ''}: ${m.text ?? m.file.name}`));
  w.last = () => w.sends.at(-1);
  w.pins = (a) => Object.keys(w.e.vault.data.pins[a].devices).map(Number);
  // w.raw sends a payload to one device as an app sends one, encrypted with
  // this device's keys: what a changed or an older app may send. w.sealed
  // sends any plaintext so.
  w.raw = (to, toId, payload) => w.sealed(to, toId, Buffer.from(JSON.stringify(payload)));
  w.sealed = async (to, toId, json) => {
    const them = Signal.ProtocolAddress.new(to, toId);
    const self = Signal.ProtocolAddress.new(address, id);
    if (!w.e.vault.data.signal.sessions[`${to}.${toId}`]) {
      const b = s.devices[`${to}.${toId}`].bundle();
      const bundle = Signal.PreKeyBundle.new(b.registrationId, toId, null, null,
        b.signedPreKey.id, Signal.PublicKey.deserialize(unb64(b.signedPreKey.pub)), unb64(b.signedPreKey.sig), Signal.PublicKey.deserialize(unb64(b.cert.identityKey)),
        b.kyberPreKey.id, Signal.KEMPublicKey.deserialize(unb64(b.kyberPreKey.pub)), unb64(b.kyberPreKey.sig));
      await Signal.processPreKeyBundle(bundle, them, self, w.e.sessions, w.e.identity, new Date(s.now));
    }
    const padded = Buffer.alloc(Math.ceil((json.length + 1) / 160) * 160);
    json.copy(padded);
    padded[json.length] = 0x80;
    const ct = await Signal.signalEncrypt(padded, them, self, w.e.sessions, w.e.identity, new Date(s.now));
    s.box[`${to}.${toId}`].push({ id: crypto.randomUUID(), from: address, fromDevice: id, fromCert: cert, type: ct.type(), body: b64(ct.serialize()) });
  };
  return w;
}
