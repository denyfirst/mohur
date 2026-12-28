// The vault is the app's whole local state in one file, encrypted with
// AES-256-GCM. Its key comes from a key provider: a KeyFile in the app, kept
// in the operating system's user store (Electron safeStorage), or a fixed
// key in tests. Writes go to a temporary file that is renamed into place, so
// a crash leaves either the old or the new state, never half of one; a
// temporary file a write could not finish is deleted then, or when the vault
// is next opened, as it holds what the vault held (S33, C102).
import crypto from 'node:crypto';
import fs from 'node:fs/promises';
import path from 'node:path';

const MAGIC = Buffer.from('MHV1');
const AAD = Buffer.from('mohur/vault/v1');

// A rename Windows refuses while a scanner or an indexer has the file open is
// tried again for about two seconds, as graceful-fs does.
const BUSY = new Set(['EPERM', 'EACCES', 'EBUSY']);
const RETRIES = [10, 20, 40, 80, 160, 320, 640, 1000];
export async function rename(from, to) {
  for (let i = 0; ; i++) {
    try {
      return await fs.rename(from, to);
    } catch (e) {
      if (!BUSY.has(e.code) || i >= RETRIES.length) throw e;
      await new Promise((r) => setTimeout(r, RETRIES[i]));
    }
  }
}

// copiesOf lists the temporary files writes to file left, file.<12 hex>.tmp.
async function copiesOf(file) {
  let names;
  try {
    names = await fs.readdir(path.dirname(file));
  } catch (e) {
    if (e.code === 'ENOENT') return [];
    throw e;
  }
  const temp = new RegExp(`^${path.basename(file).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\.[0-9a-f]{12}\\.tmp$`);
  return names.filter((n) => temp.test(n)).map((n) => path.join(path.dirname(file), n));
}

// sweep deletes them. One still open elsewhere stays for the next sweep.
async function sweep(file) {
  for (const f of await copiesOf(file)) await fs.rm(f, { force: true }).catch(() => {});
}

// replace writes bytes to a temporary file beside file, on the disk, and only
// then renames it into place: until that moment file is as it was.
async function replace(file, bytes) {
  const tmp = `${file}.${crypto.randomBytes(6).toString('hex')}.tmp`;
  try {
    const h = await fs.open(tmp, 'wx', 0o600);
    try {
      await h.writeFile(bytes);
      await h.sync();
    } finally {
      await h.close();
    }
    await rename(tmp, file);
  } catch (e) {
    await fs.rm(tmp, { force: true }).catch(() => {});
    throw e;
  }
}

// Unopenable is a vault this computer can no longer open, as opposed to one
// it cannot read just now: its key does not unseal (kind 'key'), as after
// someone else reset the Windows password, or the file is not a vault, or
// does not decrypt or read under the key (kind 'vault'). empty says no vault
// was written, so starting again loses nothing.
export class Unopenable extends Error {
  constructor(message, kind, empty = false) {
    super(message);
    this.kind = kind;
    this.empty = empty;
  }
}

const present = (file) => fs.access(file).then(() => true, () => false);

// What a vault that cannot be opened leaves is moved into set-aside/<time>,
// beside it, and deleted after 30 days: what it holds must not outlast the
// organization's retention and an erase for good, and the days give the
// person time to get help.
const ASIDE_DAYS = 30;
const stampOf = (ms) => new Date(ms).toISOString().replace(/[:.]/g, '-');
// timeOf reads the time back from a folder's name; a name that is not one
// this code makes, to the character, is none.
function timeOf(name) {
  const m = /^(\d{4}-\d{2}-\d{2})T(\d{2})-(\d{2})-(\d{2})-(\d{3})Z(?:-\d{1,2})?$/.exec(name);
  const t = m ? Date.parse(`${m[1]}T${m[2]}:${m[3]}:${m[4]}.${m[5]}Z`) : NaN;
  return Number.isFinite(t) && stampOf(t) === name.slice(0, 24) ? t : NaN;
}

// forget deletes the set-aside folders whose days are over. Folders of other
// names are not ours, and stay.
async function forget(file, clock) {
  const dir = path.join(path.dirname(file), 'set-aside');
  let names;
  try {
    names = await fs.readdir(dir);
  } catch (e) {
    if (e.code === 'ENOENT') return;
    throw e;
  }
  for (const n of names) {
    const at = timeOf(n);
    if (Number.isFinite(at) && clock() - at >= ASIDE_DAYS * 86400000) await fs.rm(path.join(dir, n), { recursive: true, force: true }).catch(() => {});
  }
  await fs.rmdir(dir).catch(() => {});
}

function decrypt(raw, key) {
  const iv = raw.subarray(4, 16);
  const body = raw.subarray(16, raw.length - 16);
  const d = crypto.createDecipheriv('aes-256-gcm', key, iv);
  d.setAAD(AAD);
  d.setAuthTag(raw.subarray(raw.length - 16));
  return Buffer.concat([d.update(body), d.final()]);
}

// KeyFile keeps the vault's key in a file beside it, sealed by the operating
// system's user store, and, while the vault changes to a new key, that one in
// a second file, file.next. So whenever the app stops, one of the two opens
// the vault: the new one once the vault was written under it, the old one
// before. seal and unseal are Electron's safeStorage in the app.
//
// Nothing brings the conversations back once the key is gone, so a key that
// is there is never written over in place (F7).
export class KeyFile {
  constructor(file, { available, seal, unseal, log = () => {} }) {
    this.file = file;
    this.next = file + '.next';
    this.available = available;
    this.seal = seal;
    this.unseal = unseal;
    this.log = log;
  }

  // #open reads a sealed key. A file that cannot be read now fails as it
  // does; one that does not unseal never will. When the system asks for the
  // key to be sealed again and that fails, the key goes on as it is, and the
  // next start tries again.
  async #open(file) {
    const sealed = await fs.readFile(file);
    let opened;
    try {
      opened = await this.unseal(sealed);
    } catch (e) {
      throw new Unopenable(`The vault key does not unseal on this computer: ${e.message}`, 'key');
    }
    if (opened.shouldReEncrypt) {
      try {
        await replace(file, await this.#sealed(String(opened.result)));
      } catch (e) {
        this.log(`the vault key was not sealed again, and stays as it was: ${e.message}`);
      }
    }
    return Buffer.from(String(opened.result), 'base64');
  }

  // #sealed seals a key, and opens it again before it is written anywhere: a
  // sealing that does not open would lose what the key protects.
  async #sealed(text) {
    const sealed = await this.seal(text);
    const { result } = await this.unseal(sealed);
    if (String(result) !== text) throw new Error('a sealed key does not open again on this computer');
    return sealed;
  }

  // read gives the key, made when there is none yet, and the new key the
  // vault may be changing to, or null. why is the error that a new key there
  // could not be read with.
  async read() {
    if (!(await this.available())) throw new Error('This computer has no protected storage for keys, so Mohur cannot keep them safely.');
    await sweep(this.file);
    await sweep(this.next);
    let key;
    try {
      key = await this.#open(this.file);
    } catch (e) {
      if (e.code !== 'ENOENT') throw e;
      key = crypto.randomBytes(32);
      const sealed = await this.#sealed(key.toString('base64'));
      await fs.mkdir(path.dirname(this.file), { recursive: true });
      // Only where there is none: the key another start made is not lost.
      await fs.writeFile(this.file, sealed, { flag: 'wx', mode: 0o600, flush: true });
    }
    // The new key may be the one the vault was written under, so one that
    // does not read is not deleted here: that waits until the vault opens
    // without it.
    let next = null;
    let why = null;
    try {
      next = await this.#open(this.next);
    } catch (e) {
      if (e.code !== 'ENOENT') why = e;
    }
    return { key, next, why };
  }

  // make writes a new key to the second file, and gives it.
  async make() {
    const key = crypto.randomBytes(32);
    await replace(this.next, await this.#sealed(key.toString('base64')));
    return key;
  }

  // keep makes the new key the key; the old one is gone.
  keep() { return rename(this.next, this.file); }

  // drop deletes the new key, unused.
  drop() { return fs.rm(this.next, { force: true }); }

  // remove deletes both, when the vault itself was deleted.
  async remove() {
    await fs.rm(this.file, { force: true });
    await this.drop();
    await sweep(this.file);
    await sweep(this.next);
  }
}

export class Vault {
  constructor(file, key, data, keys = null) {
    this.file = file;
    this.key = key;
    this.data = data;
    // keys is the KeyFile the key came from; null for a fixed key.
    this.keys = keys;
    this.chain = Promise.resolve();
  }

  // A new key the vault was written under that could not yet become the key:
  // until it does, no newer one is made, or the one the vault opens with
  // would be overwritten.
  #unkept = false;

  // open reads the vault under keys: a KeyFile, or a function that gives a
  // fixed key. A vault written under a new key before the app stopped opens
  // with it, which then becomes the key; otherwise the new key goes. A vault
  // this computer can no longer open throws Unopenable. One that may open
  // with a new key that cannot be read just now throws what that read did.
  static async open(file, keys) {
    const kf = typeof keys === 'function' ? null : keys;
    let key, next, why;
    try {
      ({ key, next, why } = kf ? await kf.read() : { key: await keys(), next: null, why: null });
      if (!Buffer.isBuffer(key) || key.length !== 32) throw new Unopenable('The vault key is not a key.', 'key');
    } catch (e) {
      if (e instanceof Unopenable) e.empty = !(await present(file));
      throw e;
    }
    await sweep(file);
    let raw;
    try {
      raw = await fs.readFile(file);
    } catch (e) {
      if (e.code !== 'ENOENT') throw e;
      if (next || why) await kf.drop();
      return new Vault(file, key, null, kf);
    }
    if (raw.length < 4 + 12 + 16 || !raw.subarray(0, 4).equals(MAGIC)) throw new Unopenable('The vault file is not a Mohur vault.', 'vault');
    let plain;
    let used = key;
    try {
      plain = decrypt(raw, key);
    } catch {
      try {
        if (!next) throw new Error('no new key');
        plain = decrypt(raw, next);
        used = next;
      } catch {
        if (why && !(why instanceof Unopenable)) throw why;
        throw new Unopenable('The vault file does not open with its key.', 'vault');
      }
    }
    let data;
    try {
      data = JSON.parse(plain.toString('utf8'));
    } catch {
      throw new Unopenable('The vault file holds no state.', 'vault');
    }
    if (next) await (used === next ? kf.keep() : kf.drop());
    // Nothing needs it, so one still open elsewhere waits for the next start.
    else if (why) await kf.drop().catch(() => {});
    return new Vault(file, used, data, kf);
  }

  // start opens the vault as the app does when it starts. One this computer
  // can no longer open is set aside, not deleted, and a new one begins: at
  // once when no vault was written, as nothing can be lost, which is so
  // after a stop in the app's first seconds; otherwise only when ask(e)
  // says so, and null when it does not. also lists what goes aside with the
  // vault. Set-aside folders whose days are over go first.
  static async start(file, keys, { ask, also = [], log = () => {}, clock = Date.now } = {}) {
    await forget(file, clock);
    try {
      return await Vault.open(file, keys);
    } catch (e) {
      if (!(e instanceof Unopenable)) throw e;
      if (!e.empty && !(await ask(e))) return null;
      const where = await Vault.setAside(file, keys, also, clock);
      log(`what this computer kept could not be opened, so it was set aside in ${where}: ${e.message}`);
      return Vault.open(file, keys);
    }
  }

  // setAside moves the vault, the copies writes left of it, what also
  // lists, and its keys into a new folder in set-aside, and gives the folder.
  // The keys go last, so a stop part way leaves a vault that still asks.
  static async setAside(file, keys, also = [], clock = Date.now) {
    const parent = path.join(path.dirname(file), 'set-aside');
    await fs.mkdir(parent, { recursive: true });
    let where;
    for (let n = 0; ; n++) {
      where = path.join(parent, stampOf(clock()) + (n ? `-${n}` : ''));
      try {
        await fs.mkdir(where);
        break;
      } catch (e) {
        if (e.code !== 'EEXIST' || n >= 99) throw e;
      }
    }
    const kf = typeof keys === 'function' ? null : keys;
    for (const from of [file, ...(await copiesOf(file)), ...also, ...(kf ? [kf.file, kf.next] : [])]) {
      if (await present(from)) await rename(from, path.join(where, path.basename(from)));
    }
    return where;
  }

  // save writes the current state. Calls are serialized, and each write sees
  // the state as it is when the write starts.
  save() {
    return this.#then(() => this.#write());
  }

  // together runs f, which changes the state in several steps, with no write
  // among them: what is on disk never holds a part of the change. f must not
  // wait for a save, which waits for it.
  together(f) {
    return this.#then(f);
  }

  // renew writes the current state under a new key and deletes the old one,
  // so no copy of the vault from before, wherever it was left, can be opened
  // (S33). It reports whether the key is new; a vault with a fixed key keeps
  // it, and one whose new key could not be made is written under the old.
  renew() {
    return this.#then(async () => {
      if (!this.keys) {
        await this.#write();
        return true;
      }
      if (this.#unkept) {
        try {
          await this.keys.keep();
          this.#unkept = false;
        } catch {
          await this.#write();
          return false;
        }
      }
      let next = null;
      try { next = await this.keys.make(); } catch { /* written under the old key */ }
      const old = this.key;
      if (next) this.key = next;
      try {
        await this.#write();
      } catch (e) {
        this.key = old;
        if (next) await this.keys.drop().catch(() => {});
        throw e;
      }
      if (!next) return false;
      // A rename that fails now is tried at the next renewal, or finished
      // when the vault is next opened: the new key opens it.
      try { await this.keys.keep(); } catch { this.#unkept = true; }
      await sweep(this.file);
      return true;
    });
  }

  // remove deletes the vault, what writes left of it, and its keys, when
  // what it holds must go and cannot be written: deleting needs no room
  // (C68). The app starts as a new one next time.
  remove() {
    return this.#then(async () => {
      await fs.rm(this.file, { force: true });
      await sweep(this.file);
      if (this.keys) await this.keys.remove();
    });
  }

  #then(f) {
    const run = this.chain.then(f, f);
    this.chain = run.catch(() => {});
    return run;
  }

  async #write() {
    const iv = crypto.randomBytes(12);
    const c = crypto.createCipheriv('aes-256-gcm', this.key, iv);
    c.setAAD(AAD);
    const body = Buffer.concat([c.update(Buffer.from(JSON.stringify(this.data), 'utf8')), c.final()]);
    const out = Buffer.concat([MAGIC, iv, body, c.getAuthTag()]);
    await fs.mkdir(path.dirname(this.file), { recursive: true });
    await replace(this.file, out);
  }
}
