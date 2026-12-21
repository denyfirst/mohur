// What the person has typed and not sent, and why something could not be
// sent, each kept with the one it is for: text for one person never turns up
// in front of another. It is held in memory alone and goes with the window.

export class Drafts {
  #typed = new Map();
  #back = new Map();
  #why = new Map();

  typed(to) { return this.#typed.get(to) || ''; }

  type(to, text) {
    if (text) this.#typed.set(to, text);
    else this.#typed.delete(to);
  }

  // giveBack returns a text that was not sent to where it was typed: after
  // those given back before it, and before what was typed since.
  giveBack(to, text) {
    const now = this.typed(to);
    const before = this.#back.get(to) || '';
    const kept = before && (now === before || now.startsWith(before + '\n')) ? before : '';
    const since = kept ? now.slice(kept.length + 1) : now;
    const back = kept ? `${kept}\n${text}` : text;
    this.#back.set(to, back);
    this.type(to, since.trim() ? `${back}\n${since}` : back);
  }

  // why is the reason the last thing for this person could not be sent, when
  // no message in the conversation says it.
  why(to) { return this.#why.get(to) || ''; }

  say(to, why) {
    if (why) this.#why.set(to, why);
    else this.#why.delete(to);
  }

  clear() {
    this.#typed.clear();
    this.#back.clear();
    this.#why.clear();
  }
}
