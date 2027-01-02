// A real browser for the tests of the admin pages and of the app's window: the
// Chrome, Edge or Chromium of this machine, without a window, driven over its
// own debugging protocol. Nothing is installed or fetched for it, and it
// reaches this machine alone. A machine without one fails the tests, as a page
// that no test opened would look tested. MOHUR_BROWSER names another program.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';

// PATIENCE is how long a page may take for anything, on a busy machine too.
const PATIENCE = 30000;

function browser() {
  const env = process.env;
  const at = {
    win32: [env.ProgramFiles, env['ProgramFiles(x86)'], env.LOCALAPPDATA].filter(Boolean)
      .flatMap((dir) => ['Microsoft/Edge/Application/msedge.exe', 'Google/Chrome/Application/chrome.exe'].map((p) => path.join(dir, p))),
    darwin: ['Google Chrome', 'Microsoft Edge', 'Chromium'].map((n) => `/Applications/${n}.app/Contents/MacOS/${n}`),
  }[process.platform] || ['/opt/google/chrome/chrome', '/opt/microsoft/msedge/msedge', '/usr/bin/chromium', '/usr/bin/chromium-browser'];
  const program = env.MOHUR_BROWSER || at.find((p) => fs.existsSync(p));
  if (!program) throw new Error('The tests of the pages need Chrome, Edge or Chromium on this machine. MOHUR_BROWSER names one that lies elsewhere.');
  return program;
}

// The keys the tests press, as Windows numbers them.
const KEYS = { Tab: 9, Enter: 13, Escape: 27, End: 35, Home: 36, ArrowUp: 38, ArrowDown: 40, Delete: 46 };

const nap = (ms) => new Promise((r) => { setTimeout(r, ms); });

// within gives what a promise gives, or fails with what words says after
// PATIENCE.
function within(promise, words) {
  let timer;
  return Promise.race([promise, new Promise((_, no) => { timer = setTimeout(() => no(new Error(words())), PATIENCE); })])
    .finally(() => clearTimeout(timer));
}

// openBrowser starts the browser with a profile of its own, which goes when it
// is closed.
export async function openBrowser() {
  const program = browser();
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-browser-'));
  const child = spawn(program, ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${dir}`, '--no-first-run', '--no-default-browser-check',
    '--disable-background-networking', '--disable-component-update', '--disable-default-apps', '--disable-extensions', '--disable-sync', '--no-proxy-server',
    '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1', '--disable-gpu', '--mute-audio',
    '--disable-background-timer-throttling', '--disable-backgrounding-occluded-windows', '--disable-renderer-backgrounding', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
  let said = '';
  let over = false;
  child.stderr.setEncoding('utf8');
  child.stderr.on('data', (text) => { said = (said + text).slice(-4000); });
  const ended = new Promise((r) => { child.once('error', (e) => { said += e.message; r(); }); child.once('exit', r); });
  const gone = ended.then(() => { over = true; throw new Error(`${program} ended by itself: ${said}`); });
  gone.catch(() => {});

  // It writes where it listens into its profile. Once it ended nothing comes,
  // and a look that went on would keep the tests from ending too.
  const port = path.join(dir, 'DevToolsActivePort');
  const listening = async () => {
    while (!over) {
      const [number, place] = fs.existsSync(port) ? fs.readFileSync(port, 'utf8').split('\n') : [];
      if (place) return `ws://127.0.0.1:${number}${place}`;
      await nap(50);
    }
    return gone;
  };
  let ws;
  const close = async () => {
    if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ id: 0, method: 'Browser.close' }));
    else child.kill();
    const slow = setTimeout(() => child.kill('SIGKILL'), 10000);
    await ended;
    clearTimeout(slow);
    // Its other processes let go of the profile a moment later.
    fs.rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 250 });
  };
  try {
    ws = new WebSocket(await within(Promise.race([listening(), gone]), () => `${program} did not start: ${said}`));
    await within(new Promise((yes, no) => { ws.onopen = yes; ws.onerror = () => no(new Error('the browser takes no connection')); }), () => 'the browser takes no connection');
  } catch (e) {
    await close();
    throw e;
  }

  let id = 0;
  const waiting = new Map();
  const listeners = new Map();
  ws.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.method) {
      const told = listeners.get(m.sessionId); // none for a page that was closed
      if (typeof told === 'function') told(m.method, m.params);
      return;
    }
    const w = waiting.get(m.id);
    if (!w) return;
    waiting.delete(m.id);
    if (m.error) w.no(new Error(`${w.method}: ${m.error.message}`)); else w.yes(m.result);
  };
  const send = (method, params = {}, sessionId = undefined) => within(Promise.race([gone, new Promise((yes, no) => {
    waiting.set(++id, { yes, no, method });
    ws.send(JSON.stringify({ id, method, params, sessionId }));
  })]), () => `the browser did not answer ${method}: ${said}`);

  return { close, page: (options) => openPage(send, listeners, options) };
}

// openPage is a tab with cookies and storage of its own. first is a function
// that runs in the page before any script of it, with what is given as with.
async function openPage(send, listeners, { first, with: given, width = 1280, height = 900 } = {}) {
  const { browserContextId } = await send('Target.createBrowserContext');
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const ask = (method, params) => send(method, params, sessionId);
  // What the page threw, and what its policy refused: nothing a test expects.
  const faults = [];
  listeners.set(sessionId, (method, p) => {
    if (method === 'Runtime.exceptionThrown') faults.push(p.exceptionDetails.exception?.description || p.exceptionDetails.text);
    if (method === 'Log.entryAdded' && p.entry.source === 'security') faults.push(p.entry.text);
  });
  await Promise.all([ask('Page.enable'), ask('Runtime.enable'), ask('Log.enable')]);
  if (first) await ask('Page.addScriptToEvaluateOnNewDocument', { source: `(${first})(${JSON.stringify(given ?? null)})` });

  const page = {
    faults,
    // size makes the window this large.
    size: (w, h) => ask('Emulation.setDeviceMetricsOverride', { width: w, height: h, deviceScaleFactor: 1, mobile: false }),
    // run gives what a function of the test gives in the page.
    async run(f, ...args) {
      const { result, exceptionDetails: e } = await ask('Runtime.evaluate', { expression: `(${f})(...${JSON.stringify(args)})`, awaitPromise: true, returnByValue: true, userGesture: true });
      if (e) throw new Error(e.exception?.description || e.text);
      return result.value;
    },
    // until waits for a function to give something true in the page, and
    // gives that.
    async until(f, ...args) {
      const end = Date.now() + PATIENCE;
      for (;;) {
        // A page being loaded cannot answer yet.
        const got = await page.run(f, ...args).catch((e) => { if (Date.now() > end) throw e; });
        if (got) return got;
        if (Date.now() > end) throw new Error(`the page never came to ${f} with ${JSON.stringify(args)}${faults.length ? `; it threw ${faults.join('; ')}` : ''}`);
        await nap(25);
      }
    },
    // go opens a page and waits for its own letters too. Until they come it is
    // drawn with letters of this machine, and as they come everything moves: a
    // button can be gone from where a press was about to find it.
    async go(url) {
      await ask('Page.navigate', { url });
      await page.until((to) => location.href.startsWith(to) && document.readyState === 'complete', new URL(url).origin);
      await page.run(() => Promise.all([...document.fonts].map((f) => f.load())).then(() => true));
    },
    // seen tells whether someone can see what a selector finds.
    seen: (selector) => page.run((s) => {
      const e = document.querySelector(s);
      return Boolean(e && e.checkVisibility({ visibilityProperty: true }) && e.getClientRects().length);
    }, selector),
    text: (selector) => page.run((s) => document.querySelector(s).textContent, selector),
    // press clicks a button with the mouse, where someone would, and fails when
    // something else lies over it. times is 2 for a double click.
    async press(selector, { words = '', times = 1, button = 'left' } = {}) {
      const at = await page.point(selector, words);
      for (let n = 1; n <= times; n++) {
        for (const type of ['mousePressed', 'mouseReleased']) await ask('Input.dispatchMouseEvent', { type, ...at, button, clickCount: n });
      }
    },
    // point moves the mouse over what a selector finds, and says where that is.
    async point(selector, words = '') {
      const at = await page.until((s, w) => {
        const e = [...document.querySelectorAll(s)].find((x) => x.textContent.includes(w) && x.checkVisibility());
        if (!e) return null;
        e.scrollIntoView({ block: 'center', behavior: 'instant' });
        const r = e.getBoundingClientRect();
        const [x, y] = [r.x + r.width / 2, r.y + r.height / 2];
        const top = document.elementFromPoint(x, y);
        return top && (e.contains(top) || top.contains(e)) ? { x, y } : null;
      }, selector, words);
      await ask('Input.dispatchMouseEvent', { type: 'mouseMoved', ...at });
      return at;
    },
    // type presses a field and puts text into it, in place of what is there.
    async type(selector, text) {
      await page.press(selector);
      await page.run((s) => document.querySelector(s).select(), selector);
      await ask('Input.insertText', { text });
    },
    // key presses a key, with Shift held if that is set. Enter types a line end,
    // without which it presses no button.
    async key(key, { shift = false } = {}) {
      for (const type of ['keyDown', 'keyUp']) {
        await ask('Input.dispatchKeyEvent', { type, key, code: key, windowsVirtualKeyCode: KEYS[key], modifiers: shift ? 8 : 0, ...(key === 'Enter' && type === 'keyDown' ? { text: '\r' } : {}) });
      }
    },
    async close() {
      listeners.delete(sessionId);
      await send('Target.disposeBrowserContext', { browserContextId });
    },
  };
  await page.size(width, height);
  return page;
}

const types = { '.mjs': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.html': 'text/html; charset=utf-8' };

// serve answers at an address of this machine: with what answer gives, or a
// file it names. It gives [status, headers, body] or a path.
export async function serve(answer) {
  const server = http.createServer(async (req, res) => {
    try {
      const got = await answer(req, new URL(req.url, 'http://127.0.0.1'));
      if (typeof got === 'string') {
        res.writeHead(200, { 'Content-Type': types[path.extname(got)] });
        res.end(fs.readFileSync(got));
      } else {
        res.writeHead(got[0], got[1]);
        res.end(got[2]);
      }
    } catch (e) {
      res.writeHead(500);
      res.end(e.message);
    }
  });
  await new Promise((r) => { server.listen(0, '127.0.0.1', r); });
  return {
    url: `http://127.0.0.1:${server.address().port}`,
    close: () => new Promise((r) => { server.close(r); server.closeAllConnections(); }),
  };
}
