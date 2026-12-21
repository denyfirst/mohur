// A file the person picked waits here, in the main process, until they send
// it or cancel. Its bytes are read once, when it is picked, so what they
// confirm is what goes, even if the file on disk changes in between. The
// window gets only a one-use token and what to show; it can neither name a
// file on disk nor send one that was not shown to it.
import crypto from 'node:crypto';

export class Picked {
  #held = null;

  // hold keeps one picked file for one conversation, replacing any other.
  hold(to, name, data) {
    if (typeof to !== 'string' || typeof name !== 'string' || !Buffer.isBuffer(data)) throw new Error('refused');
    const token = crypto.randomBytes(18).toString('base64url');
    this.#held = { token, to, name, data };
    return { token, name, size: data.length };
  }

  // take hands the file over once, only with its token and for the
  // conversation it was picked in. Any other try drops it.
  take(to, token) {
    const held = this.#held;
    this.#held = null;
    if (!held || typeof token !== 'string' || typeof to !== 'string' || token.length !== held.token.length ||
      !crypto.timingSafeEqual(Buffer.from(token), Buffer.from(held.token)) || to !== held.to) {
      throw new Error('That file is no longer waiting to be sent. Choose it again.');
    }
    return { name: held.name, data: held.data };
  }

  // cancel drops the file, if the token is the one waiting.
  cancel(token) {
    if (this.#held && typeof token === 'string' && token === this.#held.token) this.#held = null;
  }

  // drop lets the file go, whichever it is, once nothing shows it any more.
  drop() { this.#held = null; }

  get waiting() { return Boolean(this.#held); }
}
