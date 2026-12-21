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
async function rename(from, to) {
  for (let i = 0; ; i++) {
    try {
      return await fs.rename(from, to);
    } catch (e) {
      if (!BUSY.has(e.code) || i >= RETRIES.length) throw e;
      await new Promise((r) => setTimeout(r, RETRIES[i]));
    }
  }
}

// sweep deletes the temporary files writes to file left: file.<12 hex>.tmp.
// One still open elsewhere stays for the next sweep.
async function sweep(file) {
  const base = path.basename(file);
  let names;
  try {
    names = await fs.readdir(path.dirname(file));
  } catch (e) {
    if (e.code === 'ENOENT') return;
    throw e;
  }
  const temp = new RegExp(`^${base.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\.[0-9a-f]{12}\\.tmp$`);
  for (const n of names.filter((x) => temp.test(x))) await fs.rm(path.join(path.dirname(file), n), { force: true }).catch(() => {});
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
export class KeyFile {
  constructor(file, { available, seal, unseal }) {
    this.file = file;
    this.next = file + '.next';
    this.available = available;
    this.seal = seal;
    this.unseal = unseal;
  }

  async #open(file) {
    const { result, shouldReEncrypt } = await this.unseal(await fs.readFile(file));
    if (shouldReEncrypt) await this.#write(file, result);
    return Buffer.from(result, 'base64');
  }

  async #write(file, text, flag = 'w') {
    const h = await fs.open(file, flag, 0o600);
    try {
      await h.writeFile(await this.seal(text));
      await h.sync();
    } finally {
      await h.close();
    }
  }

  // read gives the key, made when there is none yet, and the new key the
  // vault may be changing to, or null.
  async read() {
    if (!(await this.available())) throw new Error('This computer has no protected storage for keys, so Mohur cannot keep them safely.');
    let key;
    try {
      key = await this.#open(this.file);
    } catch (e) {
      if (e.code !== 'ENOENT') throw e;
      key = crypto.randomBytes(32);
      await fs.mkdir(path.dirname(this.file), { recursive: true });
      await this.#write(this.file, key.toString('base64'), 'wx');
    }
    // A new key that cannot be read was never written whole, so no vault
    // was written under it, and it goes.
    let next = null;
    try {
      next = await this.#open(this.next);
    } catch (e) {
      if (e.code !== 'ENOENT') await this.drop();
    }
    return { key, next };
  }

  // make writes a new key to the second file, and gives it.
  async make() {
    const key = crypto.randomBytes(32);
    await this.#write(this.next, key.toString('base64'));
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
  // with it, which then becomes the key.
  static async open(file, keys) {
    const kf = typeof keys === 'function' ? null : keys;
    const { key, next } = kf ? await kf.read() : { key: await keys(), next: null };
    if (!Buffer.isBuffer(key) || key.length !== 32) throw new Error('vault key unavailable');
    await sweep(file);
    let raw;
    try {
      raw = await fs.readFile(file);
    } catch (e) {
      if (e.code !== 'ENOENT') throw e;
      if (next) await kf.drop();
      return new Vault(file, key, null, kf);
    }
    if (raw.length < 4 + 12 + 16 || !raw.subarray(0, 4).equals(MAGIC)) throw new Error('vault file is not a Mohur vault');
    let plain;
    let used = key;
    try {
      plain = decrypt(raw, key);
    } catch (e) {
      if (!next) throw e;
      plain = decrypt(raw, next);
      used = next;
    }
    if (next) await (used === next ? kf.keep() : kf.drop());
    return new Vault(file, used, JSON.parse(plain.toString('utf8')), kf);
  }

  // save writes the current state. Calls are serialized, and each write sees
  // the state as it is when the write starts.
  save() {
    return this.#then(() => this.#write());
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
    const tmp = this.file + '.' + crypto.randomBytes(6).toString('hex') + '.tmp';
    try {
      const h = await fs.open(tmp, 'wx', 0o600);
      try {
        await h.writeFile(out);
        await h.sync();
      } finally {
        await h.close();
      }
      await rename(tmp, this.file);
    } catch (e) {
      await fs.rm(tmp, { force: true }).catch(() => {});
      throw e;
    }
  }
}
