// The app's window in a real browser: the page the app shows, under the
// policy it carries, with the engine behind it played here.
import assert from 'node:assert/strict';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { openBrowser, serve } from '../testing/browser.mjs';

const files = path.resolve(import.meta.dirname, '..', 'src', 'renderer');

let browser;
let site;
before(async () => {
  site = await serve(async (_req, url) => path.join(files, url.pathname === '/' ? 'index.html' : path.basename(url.pathname)));
  browser = await openBrowser();
});
after(async () => {
  await browser?.close();
  await site?.close();
});

// played stands in for what preload.cjs gives the window: state is what the
// engine says, and says holds, by call, what it gives or the error it throws.
function played({ state, says }) {
  window.says = says;
  window.asked = [];
  window.engine = state;
  window.mohur = new Proxy({}, { get: (_, call) => async (...args) => {
    if (call.startsWith('on')) return undefined;
    if (call === 'state') return structuredClone(window.engine);
    window.asked.push([call, ...args]);
    const say = window.says[call];
    if (say?.fails) throw new Error(say.fails);
    return say === undefined ? { devices: [], notices: [] } : say;
  } });
}

async function opened(t, state, says = {}) {
  const page = await browser.page({ first: played, with: { state, says } });
  t.after(() => page.close());
  await page.go(site.url);
  await page.until(() => !('loading' in document.body.dataset));
  return page;
}

const leyla = 'leyla@beta.example';
const joined = {
  joined: true, online: true, removed: '', me: { address: 'kamran@beta.example', name: 'Kamran Aliyev', org: 'Beta LLC', domain: 'beta.example' },
  people: [{ address: leyla, name: 'Leyla Hasanova', org: 'Beta LLC', domain: 'beta.example', own: true, last: 'report.pdf', lastOut: false, lastAt: 5000, unread: 0 }],
  partners: [], heldPartners: [],
  convs: { [leyla]: [{ id: 'f1', dir: 'in', kind: 'file', at: 5000, file: { name: 'report.pdf', size: 2048, saveable: true } }] },
};

test('what cannot be shown on a join view is said there, on each of them (C16)', async (t) => {
  const why = 'This page is missing from the app. Install Mohur again.';
  const kept = { org: 'Beta LLC', until: 0 };
  const page = await opened(t, { joined: false, kept }, { policy: { fails: why }, backToKept: { fails: 'Not now.' } });
  const says = () => page.until(() => document.getElementById('join-problem').textContent);
  for (const [view, there] of [['#invite-view', '#to-link'], ['#link-view', '#to-invite']]) {
    assert.ok(await page.seen(view), view);
    for (const policy of ['terms', 'privacy']) {
      assert.ok(!await page.seen('#join-problem'), view);
      await page.press(`${view} [data-policy="${policy}"]`);
      assert.equal(await says(), why);
      assert.ok(await page.seen('#join-problem'), `${view}: what went wrong is hidden`);
      // The other view starts with nothing said.
      await page.press(there);
      assert.ok(!await page.seen('#join-problem'), view);
      await page.press(there === '#to-link' ? '#to-invite' : '#to-link');
    }
    await page.press(there);
  }
  await page.run(() => { window.engine.linking = { org: 'Beta LLC', domain: 'beta.example', number: '123456' }; });
  await page.press('#kept-back');
  await page.until(() => !document.getElementById('wait-view').hidden);
  await page.press('#kept-back');
  assert.equal(await says(), 'Not now.');
  assert.ok(await page.seen('#join-problem'), 'what went wrong is hidden while the number is checked');
  assert.deepEqual(page.faults, []);
});

test('the terms and the privacy page open over a join view and close again (C16)', async (t) => {
  const page = await opened(t, { joined: false }, { policy: [{ t: 'h1', inline: [{ t: 'text', text: 'Mohur privacy' }] }] });
  await page.press('#invite-view [data-policy="privacy"]');
  await page.until(() => document.getElementById('policy-dialog').open);
  assert.ok(!await page.seen('#join-problem'));
  await page.press('#policy-close');
  assert.ok(!await page.run(() => document.getElementById('policy-dialog').open));
  assert.deepEqual(await page.run(() => window.asked), [['policy', 'privacy']]);
  assert.deepEqual(page.faults, []);
});

test('a file says Saved only once it is, and why when it is not (C104)', async (t) => {
  const page = await opened(t, joined);
  await page.press('button.person');
  const save = 'button[data-save="f1"]';
  const says = async (say) => {
    await page.run((x) => { window.says.saveFile = x; }, say);
    await page.press(save);
    await page.until((s) => !document.querySelector(s).disabled && window.asked.some(([call]) => call === 'saveFile'), save);
    await page.run(() => { window.asked = window.asked.filter(([call]) => call !== 'saveFile'); });
    return [await page.text(save), await page.text('[data-save-why="f1"]'), await page.seen('#toast') ? await page.text('#toast') : ''];
  };
  assert.equal(await page.text(save), 'Save');
  // Cancel in the dialog where to save it.
  assert.deepEqual(await says(null), ['Save', '', '']);
  assert.deepEqual(await says({ fails: 'The disk is full.' }), ['Save', 'The disk is full.', '']);
  assert.deepEqual(await says({ marked: true, opened: true, folder: 'Downloads' }), ['Saved', '', '']);
  assert.deepEqual(await says({ marked: true, opened: false, folder: 'Downloads' }), ['Saved', '', 'Saved in Downloads.']);
  assert.deepEqual(page.faults, []);
});
