// What becomes of a crash. The window's page runs in a process of its own,
// which can end while the app goes on: out of memory on a very long
// conversation, say. The window would then stay blank (C107), so the app
// opens the page again.
import fs from 'node:fs/promises';
import path from 'node:path';

// The page is opened again this many times within this long; past that
// something ends it each time, and the person is asked.
export const TIMES = 3;
export const WITHIN = 10 * 60000;

export class Reopener {
  // When the page ended lately, by a counter no one sets.
  #ended = [];
  #asking = false;
  // Whether the window has yet to say that it was opened again.
  reopened = false;

  // alive says whether the window is still there, open opens its page, ask
  // asks the person whether to open it again, quit ends the app, and tell
  // says whether there is anything to say in the window.
  constructor({ alive, open, ask, quit, tell = () => true, log = () => {}, clock = () => performance.now() }) {
    Object.assign(this, { alive, open, ask, quit, tell, log, clock });
  }

  // gone is told how the page's process ended.
  async gone({ reason, exitCode }) {
    if (this.#asking || !this.alive()) return;
    const now = this.clock();
    this.#ended = [...this.#ended.filter((t) => now - t < WITHIN), now];
    this.log(`the window's page ended: ${reason}, ${exitCode}`);
    if (this.#ended.length > TIMES) {
      this.#asking = true;
      let again;
      try { again = await this.ask(); } finally { this.#asking = false; }
      if (!this.alive()) return;
      if (!again) { this.quit(); return; }
      this.#ended = [];
    }
    this.reopened = Boolean(this.tell());
    this.open();
  }

  // seen is called once the person has read that the window was opened again.
  seen() { this.reopened = false; }
}

// dropReports deletes the crash reports in the crash reporter's folder. A
// report can hold parts of open messages. The folder itself stays, as the
// reporter still writes to it. What cannot be deleted now goes at the next
// start.
export async function dropReports(dir) {
  const reports = path.join(dir, 'reports');
  const names = await fs.readdir(reports).catch(() => []);
  await Promise.all(names.filter((n) => n.endsWith('.dmp')).map((n) =>
    fs.rm(path.join(reports, n), { force: true, recursive: true, maxRetries: 10, retryDelay: 100 }).catch(() => {})));
}
