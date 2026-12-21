// Saving a file that came through Mohur where the person chose. It gets the
// mark a browser gives a download, so that Windows asks before it runs one,
// and Office opens one closed to changes, with its macros blocked.
import crypto from 'node:crypto';
import fs from 'node:fs/promises';
import path from 'node:path';
import { rename } from './vault.mjs';

// The mark says that the file came from the internet and nothing more: Windows
// can ask Microsoft about an address in it, which would tell who writes to
// whom.
export const MARK = '[ZoneTransfer]\r\nZoneId=3\r\n';

// writeMark says whether the drive took the mark. One without streams, as
// most USB sticks, takes none.
async function writeMark(file) {
  if (process.platform !== 'win32') return false;
  try {
    await fs.writeFile(file + ':Zone.Identifier', MARK);
    return true;
  } catch {
    return false;
  }
}

// saveFile writes data as file and says whether it is marked. It is marked
// and whole before it gets its name, so no one opens it sooner, and when it
// cannot be saved, a file that had the name stays as it was.
export async function saveFile(file, data, { mark = writeMark, move = rename } = {}) {
  const part = path.join(path.dirname(file), `mohur-${crypto.randomBytes(6).toString('hex')}.tmp`);
  try {
    const h = await fs.open(part, 'wx');
    let marked;
    try {
      marked = await mark(part);
      await h.writeFile(data);
    } finally {
      await h.close();
    }
    await move(part, file);
    return marked;
  } catch (e) {
    await fs.rm(part, { force: true, maxRetries: 10, retryDelay: 100 }).catch(() => {});
    throw new Error(trouble(e.code), { cause: e });
  }
}

function trouble(code) {
  if (code === 'ENOSPC') return 'There is not enough room on that drive.';
  if (['EPERM', 'EACCES', 'EBUSY', 'EROFS'].includes(code)) return 'The file could not be saved there. That folder may not take new files, or a file with that name is open in another program.';
  return 'The file could not be saved there. Choose another folder.';
}
