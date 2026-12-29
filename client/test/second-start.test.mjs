// A second start of the app opens nothing: two apps on one vault would delete
// each other's writes (C108). main.mjs runs here as it is, with Electron
// played: every call to it is written down.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { registerHooks } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { after, test } from 'node:test';

const names = ['app', 'BrowserWindow', 'crashReporter', 'dialog', 'ipcMain', 'Menu', 'nativeTheme', 'protocol', 'safeStorage', 'session', 'shell'];
const electron = 'data:text/javascript,' + encodeURIComponent(names.map((n) => `export const ${n} = globalThis.electron.${n};`).join('\n'));
const hooks = registerHooks({
  // Each start asks for its own: a module is made once for an address.
  resolve: (name, context, next) => (name === 'electron' ? { url: `${electron}%0A//${new URL(context.parentURL).search}`, shortCircuit: true } : next(name, context)),
});
after(() => hooks.deregister());

// start runs the app as Electron does, in a folder that holds a crash report,
// and gives what it asked of Electron.
async function start(first) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-start-'));
  const report = path.join(dir, 'Crashpad', 'report.dmp');
  fs.mkdirSync(path.dirname(report));
  fs.writeFileSync(report, 'a report of the app that runs');
  const calls = [];
  const gives = {
    'app.requestSingleInstanceLock': () => first,
    'app.getPath': () => dir,
    'app.whenReady': () => Promise.resolve(),
    'safeStorage.isAsyncEncryptionAvailable': () => Promise.resolve(false),
  };
  const thing = (name) => new Proxy(function () {}, {
    get: (_, key) => (name === 'app' && key === 'isPackaged' ? false : typeof key === 'symbol' || key === 'then' ? undefined : thing(`${name}.${key}`)),
    apply: (_, _this, args) => { calls.push(name); return gives[name] ? gives[name](...args) : undefined; },
    construct: () => { calls.push(`new ${name}`); return thing(name); },
  });
  globalThis.electron = Object.fromEntries(names.map((n) => [n, thing(n)]));
  try {
    await import(`../src/main.mjs?first=${first}`);
    // Until it is through with whenReady, which here comes at once.
    for (let i = 0; i < 100 && !calls.includes('dialog.showErrorBox'); i++) await new Promise((r) => { setTimeout(r, 10); });
    return { calls, report: fs.existsSync(report), files: fs.readdirSync(dir) };
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

test('a second start quits and opens nothing: no vault, no window, no crash reporter', async () => {
  const second = await start(false);
  assert.ok(second.calls.includes('app.quit'), 'it goes on running');
  const opens = second.calls.filter((c) => /^(new BrowserWindow|crashReporter|safeStorage|dialog|ipcMain|Menu|session|protocol\.handle|app\.setPath)/.test(c));
  assert.deepEqual(opens, []);
  assert.ok(second.report, 'it deleted the crash report of the app that runs');
  assert.deepEqual(second.files, ['Crashpad']);

  // The first start does each of these, so the calls above would be seen.
  const one = await start(true);
  for (const call of ['Menu.setApplicationMenu', 'crashReporter.start', 'protocol.handle', 'safeStorage.isAsyncEncryptionAvailable', 'dialog.showErrorBox']) assert.ok(one.calls.includes(call), `${call} in ${one.calls}`);
  assert.ok(!one.report);
});
