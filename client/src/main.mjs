// Mohur desktop app, main process. It owns the engine and the keys; the
// window is sandboxed, has no Node, loads only the app's own files and
// reaches the engine through the few calls preload.cjs exposes.
import './installed.mjs';
import { app, BrowserWindow, crashReporter, dialog, ipcMain, Menu, nativeTheme, protocol, safeStorage, session, shell } from 'electron';
import { rmSync } from 'node:fs';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { dropReports, Reopener } from './core/crashes.mjs';
import { Engine, NotSent } from './core/engine.mjs';
import { canRun, cleanFileName, nameToSave } from './core/files.mjs';
import { Net } from './core/net.mjs';
import { PAGE, SCHEME, servePage } from './core/page.mjs';
import { Picked } from './core/picked.mjs';
import { parsePolicy, POLICIES } from './core/policy.mjs';
import { saveFile } from './core/saving.mjs';
import { KeyFile, Vault } from './core/vault.mjs';

const here = path.dirname(fileURLToPath(import.meta.url));
const rendererDir = path.join(here, 'renderer');
protocol.registerSchemesAsPrivileged([{ scheme: SCHEME, privileges: { standard: true, secure: true } }]);
// The privacy page and terms of use ship with the app (docs/policies).
const policyDir = app.isPackaged ? path.join(process.resourcesPath, 'policies') : path.join(here, '..', '..', 'docs', 'policies');

// --profile=name keeps a separate person on the same computer (for trying two
// people side by side). Names are letters and digits only.
const profileArg = process.argv.find((a) => a.startsWith('--profile='));
const profile = profileArg ? profileArg.slice(10).replace(/[^a-zA-Z0-9]/g, '').slice(0, 32) : '';
if (profile) app.setPath('userData', path.join(app.getPath('appData'), 'Mohur', 'profiles', profile));

// The crash reporter's folder.
const crashDir = path.join(app.getPath('userData'), 'Crashpad');

// A second start only brings the first one's window to the front: it opens
// nothing, as two apps on one vault would delete each other's writes (C108).
const primary = app.requestSingleInstanceLock();
if (!primary) {
  app.quit();
} else {
  // The app's own crash reporter sends nothing, and what it wrote is deleted:
  // right after a crash of the window, here after one of the app itself. A
  // crash dump can hold parts of open messages. It catches a crash before
  // Windows Error Reporting can, but not every kind: a fast fail, as after a
  // stack buffer overrun, ends the process at once, and Windows handles it
  // (C143).
  try { rmSync(crashDir, { recursive: true, force: true }); } catch { /* still in use; next start */ }
  app.setPath('crashDumps', crashDir);
  crashReporter.start({ uploadToServer: false });
}

let win = null;
let engine = null;

// The vault's key is kept sealed by Windows for this user.
function vaultKeys() {
  return new KeyFile(path.join(app.getPath('userData'), 'vault.key'), {
    available: () => safeStorage.isAsyncEncryptionAvailable(),
    seal: (text) => safeStorage.encryptStringAsync(text),
    unseal: (sealed) => safeStorage.decryptStringAsync(sealed),
    log: (m) => console.log('[mohur]', m),
  });
}

// askStartAgain asks the person what to do when what Mohur keeps here can
// no longer be opened (C100). Quit, the default, leaves everything as it is.
async function askStartAgain(e) {
  const why = e.kind === 'key'
    ? 'Windows no longer opens the key that protects your conversations on this computer. This happens when someone else reset your Windows password, or when your Windows account was copied to another computer.'
    : 'The file that holds your conversations on this computer cannot be read: it is damaged, or its key was replaced.';
  const { response } = await dialog.showMessageBox({
    type: 'error',
    title: 'Mohur',
    message: 'Mohur cannot open what it keeps on this computer',
    detail: `${why}\n\nYou can start again on this computer. Your conversations here are moved into a folder and deleted after 30 days, and Mohur starts as new: join with a new invite from your admin, or from another of your computers. Then ask your admin to remove this computer's old entry, or remove it yourself from another of your computers.`,
    buttons: ['Quit', 'Start again on this computer'],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  });
  return response === 1;
}

// The window's page is opened again when its process ends without the app
// (C107); when it keeps ending, the person is asked.
const reopener = new Reopener({
  alive: () => Boolean(win) && !win.isDestroyed(),
  open: openPage,
  ask: askOpenAgain,
  quit: () => win.destroy(),
  tell: () => engine.joined,
  log: (m) => console.log('[mohur]', m),
});

async function askOpenAgain() {
  const box = {
    type: 'error',
    title: 'Mohur',
    message: 'Mohur’s window keeps failing',
    detail: 'It had to be opened again several times in the last few minutes. Your conversations are safe on this computer, and new messages still arrive.\n\nIf it fails again, restart your computer, and tell your admin if that does not help.',
    buttons: ['Open it again', 'Quit Mohur'],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  };
  const { response } = await (win.isVisible() ? dialog.showMessageBox(win, box) : dialog.showMessageBox(box));
  return response === 0;
}

function openPage() {
  win.loadURL(PAGE).catch((e) => console.log('[mohur] the window\'s page did not open:', e.message));
}

// openEngine opens the vault and the engine on it, or gives null when the
// person chose to quit.
async function openEngine() {
  const dir = app.getPath('userData');
  const vault = await Vault.start(path.join(dir, 'vault.bin'), vaultKeys(), {
    ask: askStartAgain,
    also: [path.join(dir, 'sent')],
    log: (m) => console.log('[mohur]', m),
  });
  if (!vault) return null;
  // MOHUR_RESOLVER and MOHUR_EXTRA_CA are for the local lab, and only when the
  // app runs from its source. Certificates are verified either way.
  const lab = app.isPackaged ? {} : process.env;
  const extraCA = lab.MOHUR_EXTRA_CA ? await fs.readFile(lab.MOHUR_EXTRA_CA, 'utf8') : undefined;
  const net = new Net({ resolver: lab.MOHUR_RESOLVER || undefined, extraCA });
  const e = new Engine(vault, net, { label: os.hostname().slice(0, 60) || 'Computer', log: (m) => console.log('[mohur]', m), appVersion: app.getVersion() });
  e.on('update', () => win && !win.isDestroyed() && win.webContents.send('update'));
  // A computer answered the code this one shows.
  e.on('link', () => win && !win.isDestroyed() && win.webContents.send('link'));
  return e;
}

function fromApp(event) {
  return event.senderFrame && event.senderFrame.url === PAGE;
}

function handle(name, fn) {
  ipcMain.handle(name, async (event, arg) => {
    if (!fromApp(event)) throw new Error('refused');
    return fn(arg);
  });
}

const str = (v, max) => {
  if (typeof v !== 'string' || v.length > max) throw new Error('refused');
  return v;
};

const MAX_FILE = 100 * 1024 * 1024;
const picked = new Picked();
// The window asks every few seconds whether the person added this computer;
// one question at a time, so the certificate is taken once.
let asking = null;

const deviceId = (v) => {
  if (!Number.isInteger(v) || v < 1 || v > 0xffffffff) throw new Error('refused');
  return v;
};

function wire() {
  // The window names the conversation it has open, and how many of its
  // messages it shows; it gets no other conversation.
  handle('state', (view) => ({
    ...engine.snapshot({
      open: view && typeof view.open === 'string' && view.open.length <= 320 ? view.open : null,
      count: view && Number.isSafeInteger(view.count) && view.count > 0 ? view.count : undefined,
    }),
    reopened: reopener.reopened,
  }));
  handle('reopened-seen', () => reopener.seen());
  handle('preview-invite', (text) => engine.previewInvite(str(text, 300)));
  handle('join', async (text) => {
    const me = await engine.join(str(text, 300));
    await engine.syncContacts().catch(() => {});
    engine.start();
    return me;
  });
  // Adding this computer to an account the person already has, with a code
  // shown on a device they use.
  handle('ask-to-add', (text) => engine.askToAdd(str(text, 300)));
  handle('added-yet', () => {
    asking ||= (async () => {
      const r = await engine.addedYet();
      if (r.state === 'added') {
        await engine.syncContacts().catch(() => {});
        engine.start();
      }
      return r;
    })().finally(() => { asking = null; });
    return asking;
  });
  handle('forget-link', () => engine.forgetLink());
  // Joining again, after the server removed this computer or no longer knows
  // it, and going back to reading what was set aside.
  handle('join-again', () => engine.joinAgain());
  handle('back-to-kept', async () => {
    await engine.backToKept();
    engine.start();
  });
  // The person's devices, and adding and removing them from here.
  handle('devices', () => engine.ownDevices());
  handle('show-code', () => engine.showCode());
  handle('code-answered', () => engine.codeAnswered());
  handle('approve-code', () => engine.approveCode());
  handle('cancel-code', () => engine.cancelCode());
  handle('remove-device', (id) => engine.removeDevice(deviceId(id)));
  handle('dismiss-notice', (id) => engine.dismissNotice(str(id, 64)));
  // The window hears true for what went or waits to go, and false for what
  // stays in its conversation as not sent, which says why there itself. Only
  // what left nothing there is an error. The engine says so itself when a
  // text is too long.
  const told = (sending) => sending.then(() => true, (e) => { if (e instanceof NotSent) return false; throw e; });
  handle('send', ({ to, text } = {}) => told(engine.sendText(str(to, 300), str(text, 200000))));
  // Sending a file takes two steps: the person picks it, sees what they
  // picked, and only then sends it. The bytes stay here in between.
  handle('pick-file', async ({ to } = {}) => {
    str(to, 300);
    const pick = await dialog.showOpenDialog(win, { title: 'Choose a file to send', properties: ['openFile'] });
    if (pick.canceled || !pick.filePaths[0]) return null;
    const file = pick.filePaths[0];
    const st = await fs.stat(file);
    if (!st.isFile()) throw new Error('Choose a file.');
    if (st.size > MAX_FILE) throw new Error('Files can be up to 100 MB.');
    const data = await fs.readFile(file);
    if (data.length > MAX_FILE) throw new Error('Files can be up to 100 MB.');
    return picked.hold(to, cleanFileName(path.basename(file)), data);
  });
  handle('send-picked', ({ to, token } = {}) => {
    const f = picked.take(str(to, 300), str(token, 64));
    return told(engine.sendFile(to, { name: f.name, type: '', data: f.data }));
  });
  handle('cancel-picked', ({ token } = {}) => {
    picked.cancel(str(token, 64));
    return true;
  });
  handle('save-file', async ({ address, id } = {}) => {
    const f = await engine.openFile(str(address, 300), str(id, 64));
    const downloads = app.getPath('downloads');
    const target = await dialog.showSaveDialog(win, { title: 'Save file', defaultPath: path.join(downloads, nameToSave(f.name, downloads)) });
    if (target.canceled || !target.filePath) return null;
    const marked = await saveFile(target.filePath, f.data);
    // What can run a program is not put one double click away.
    const folder = path.dirname(target.filePath);
    const opened = !canRun(path.basename(target.filePath));
    if (opened) shell.showItemInFolder(target.filePath);
    return { marked, opened, folder: path.basename(folder) || folder };
  });
  handle('delete-for-me', ({ address, id, mine } = {}) => engine.deleteForMe(str(address, 300), str(id, 64), mine === true));
  handle('refresh', () => engine.syncContacts(true));
  handle('read', (address) => engine.markRead(str(address, 300)));
  handle('block', (address) => engine.block(str(address, 300)));
  handle('unblock', (address) => engine.unblock(str(address, 300)));
  handle('report', ({ address, reason, note } = {}) => engine.report(str(address, 300), str(reason, 20), str(note || '', 4000)));
  handle('policy', async (name) => {
    if (!POLICIES.includes(name)) throw new Error('refused');
    return parsePolicy(await fs.readFile(path.join(policyDir, name + '.md'), 'utf8'));
  });
}

function harden() {
  protocol.handle(SCHEME, servePage(rendererDir, fs.readFile));
  session.defaultSession.setPermissionRequestHandler((_wc, _perm, cb) => cb(false));
  session.defaultSession.setPermissionCheckHandler(() => false);
  app.on('web-contents-created', (_e, contents) => {
    contents.on('will-navigate', (ev) => ev.preventDefault());
    contents.on('will-redirect', (ev) => ev.preventDefault());
    contents.setWindowOpenHandler(() => ({ action: 'deny' }));
    contents.on('will-attach-webview', (ev) => ev.preventDefault());
  });
}

function createWindow() {
  win = new BrowserWindow({
    width: 1120, height: 740, minWidth: 760, minHeight: 520, show: false, title: 'Mohur',
    icon: path.join(here, '..', 'assets', 'mohur-256.png'),
    backgroundColor: nativeTheme.shouldUseDarkColors ? '#0d1015' : '#f5f7fa', autoHideMenuBar: true,
    webPreferences: {
      preload: path.join(here, 'preload.cjs'), contextIsolation: true, sandbox: true, nodeIntegration: false,
      webSecurity: true, devTools: !app.isPackaged, spellcheck: false,
    },
  });
  win.once('ready-to-show', () => win.show());
  // Coming to the front reads the list again if it is not fresh, tries to
  // connect again at once after a refusal or a certificate problem, as the
  // person may have just set it right, and stops the taskbar flashing that a
  // new message started.
  win.on('focus', () => {
    win.flashFrame(false);
    if (engine && engine.joined) {
      engine.retryNow();
      engine.refreshIfStale().catch(() => {});
    }
  });
  // The page puts the unread count in its title, "(2) Mohur"; a higher count
  // while the window is in the background flashes it in the taskbar.
  let unread = 0;
  win.on('page-title-updated', (_ev, title) => {
    const n = Number((/^\((\d+)\)/.exec(title) || [])[1] || 0);
    if (n > unread && !win.isFocused()) win.flashFrame(true);
    unread = n;
  });
  // A file waiting to be sent was shown only by the page that ended.
  win.webContents.on('render-process-gone', (_ev, details) => {
    picked.drop();
    dropReports(crashDir);
    setImmediate(() => reopener.gone(details).catch((e) => console.log('[mohur] the window was not opened again:', e.message)));
  });
  openPage();
}

// Chromium starts its other processes, such as the graphics one, again by
// itself.
app.on('child-process-gone', () => dropReports(crashDir));

app.on('second-instance', () => {
  if (win) { if (win.isMinimized()) win.restore(); win.focus(); }
});

app.whenReady().then(async () => {
  if (!primary) return;
  Menu.setApplicationMenu(Menu.buildFromTemplate([{ role: 'editMenu' }, { role: 'windowMenu' }]));
  harden();
  try {
    engine = await openEngine();
  } catch (e) {
    // A file that cannot be read just now, which a start again may read.
    dialog.showErrorBox('Mohur cannot start', e.code
      ? `Mohur could not read its files on this computer. Start it again; if this goes on, tell your admin what it says here:\n\n${e.message}`
      : e.message);
    app.quit();
    return;
  }
  if (!engine) {
    app.quit();
    return;
  }
  wire();
  createWindow();
  // An app not joined yet asks its server nothing, but what it set aside to
  // join again is still deleted in time.
  if (engine.joined) engine.syncContacts().catch(() => {});
  engine.start();
});

app.on('window-all-closed', async () => {
  if (engine) await engine.stop();
  app.quit();
});
