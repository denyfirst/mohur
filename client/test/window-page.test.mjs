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
    if (call === 'onUpdate') window.updated = args[0];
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

// talk is a conversation with Leyla: a file and a text from her, and two
// messages to her, the last of which waits.
const talk = { ...joined, convs: { [leyla]: [
  { id: 'm1', dir: 'in', kind: 'file', at: 5000, file: { name: 'report.pdf', size: 2048, saveable: true } },
  { id: 'm2', dir: 'in', kind: 'text', text: 'Here it is.', at: 6000 },
  { id: 'n', dir: 'system', kind: 'notice', text: 'Leyla added a device.', at: 6500 },
  { id: 'm2', dir: 'out', kind: 'text', text: 'Thank you.\nAll of it?', at: 7000, status: 'read', readAt: 7500, deliveredAt: 7400 },
  { id: 'm3', dir: 'out', kind: 'text', text: 'Waits.', at: 8000, status: 'waiting' }] } };
const at = (key) => `.msg[data-key="${key}"]`;
const open = (page) => page.run(() => document.getElementById('delete-dialog').open);
// loses has the engine say from now on that a message is not there.
const loses = (page, dir, id) => page.run((who, d, i) => { window.engine.convs[who] = window.engine.convs[who].filter((x) => x.dir !== d || x.id !== i); }, leyla, dir, id);
const focused = (page) => page.run(() => document.activeElement.dataset.key || document.activeElement.id);
const calls = (page, name) => page.run((n) => window.asked.filter(([call]) => call === n), name);

test('a message is deleted with the bin beside it, after one question, and nothing else is', async (t) => {
  const page = await opened(t, talk);
  await page.press('button.person');
  const clear = (key) => page.run((s) => getComputedStyle(document.querySelector(s + ' .bin')).opacity, at(key));
  // The bin shows with the pointer on its message, and stays on the way to it.
  await page.point('#conv-name');
  await page.until((s) => getComputedStyle(document.querySelector(s)).opacity === '0', at('out m2') + ' .bin');
  await page.point(at('out m2'));
  await page.until((s) => getComputedStyle(document.querySelector(s)).opacity === '1', at('out m2') + ' .bin');
  assert.equal(await clear('in m2'), '0');
  assert.equal(await page.run(() => document.querySelectorAll('.msg.system .bin').length), 0, 'a notice is not deleted');
  await page.press(at('out m2') + ' .bin');
  assert.ok(await open(page));
  assert.deepEqual([await page.text('#delete-title'), await page.text('#delete-what'), await page.text('#delete-me-text')],
    ['Delete this message?', 'Thank you.\nAll of it?', 'From your computers only. Leyla keeps it and is not told.']);
  // Enter leaves everything as it was: Cancel has the focus.
  assert.equal(await focused(page), 'delete-cancel');
  await page.key('Enter');
  await page.until(() => !document.getElementById('delete-dialog').open);
  assert.deepEqual(await calls(page, 'deleteForMe'), []);
  await page.until(() => document.activeElement.id === 'text');

  // Of two with one id, the one pressed goes.
  await page.press(at('out m2') + ' .bin');
  await loses(page, 'out', 'm2');
  await page.press('#delete-me');
  await page.until(() => !document.getElementById('delete-dialog').open);
  assert.deepEqual(await calls(page, 'deleteForMe'), [['deleteForMe', leyla, 'm2', true]]);
  assert.deepEqual(await page.run(() => [...document.querySelectorAll('.msg[data-key]')].map((li) => li.dataset.key)), ['in m1', 'in m2', 'out m3']);
  await page.until(() => document.activeElement.id === 'text');
  assert.deepEqual(page.faults, []);
});

test('the question says what is deleted, and what stays', async (t) => {
  const page = await opened(t, talk);
  await page.press('button.person');
  const says = async (key) => {
    await page.press(at(key) + ' .bin');
    const said = [await page.text('#delete-title'), await page.text('#delete-what'), await page.text('#delete-me-text')];
    await page.press('#delete-cancel');
    await page.until(() => !document.getElementById('delete-dialog').open);
    return said;
  };
  assert.deepEqual(await says('in m1'), ['Delete this file?', 'PDFreport.pdf', 'From your computers only. Leyla keeps it and is not told. A copy you saved stays where it is.']);
  assert.deepEqual(await says('out m3'), ['Delete this message?', 'Waits.', 'From your computers. Mohur stops sending it, unless it has gone already.']);
  await page.run((who) => { Object.assign(window.engine.convs[who].at(-1), { status: 'failed', reason: 'Refused.' }); window.engine.removed = 'This computer was removed.'; }, leyla);
  await page.press('button.person');
  await page.until(() => document.querySelector('.msg[data-status="failed"]'));
  assert.equal((await says('out m3'))[2], 'From this computer. It was not sent to Leyla.');
  // What went wrong is said, and the question closes.
  await page.run(() => { window.says.deleteForMe = { fails: 'This computer could not save that.' }; });
  for (let n = 1; n <= 2; n++) {
    await page.press(at('in m2') + ' .bin');
    await page.press('#delete-me');
    await page.until(() => !document.getElementById('delete-dialog').open);
    assert.equal(await page.text('#toast'), 'This computer could not save that.');
    // The next question can be answered as the first.
    assert.deepEqual(await calls(page, 'deleteForMe'), Array(n).fill(['deleteForMe', leyla, 'm2', false]));
  }
  assert.deepEqual(page.faults, []);
});

test('the keys go from message to message, delete one, and lose no place', async (t) => {
  const page = await opened(t, talk);
  await page.press('button.person');
  await page.until(() => document.activeElement.id === 'text');
  // The whole conversation is one stop, at the newest message.
  const stops = () => page.run(() => [...document.querySelectorAll('.msg[tabindex="0"], .bin[tabindex="0"]')].map((e) => e.dataset.key));
  assert.deepEqual(await stops(), ['out m3']);
  await page.run((s) => document.querySelector(s).focus(), at('out m3'));
  const went = [];
  for (const key of ['ArrowDown', 'ArrowUp', 'ArrowUp', 'Home', 'ArrowUp', 'ArrowDown', 'End']) {
    await page.key(key);
    went.push(await focused(page));
  }
  assert.deepEqual(went, ['out m3', 'out m2', 'in m2', 'in m1', 'in m1', 'in m2', 'out m3']);
  await page.key('ArrowUp');
  assert.deepEqual(await stops(), ['out m2']);

  // A message that comes draws the conversation anew: the place is kept.
  await page.run((who) => { window.engine.convs[who].push({ id: 'm4', dir: 'in', kind: 'text', text: 'More.', at: 9000 }); window.updated(); }, leyla);
  await page.until((s) => document.querySelector(s), at('in m4'));
  assert.equal(await focused(page), 'out m2');
  assert.deepEqual(await stops(), ['out m2']);
  // So is that of a file's Save.
  await page.run(() => document.querySelector('[data-save]').focus());
  await page.run((who) => { window.engine.convs[who].at(-1).text = 'More, changed.'; window.updated(); }, leyla);
  await page.until((s) => document.querySelector(s).textContent.includes('changed'), at('in m4'));
  assert.equal(await page.run(() => document.activeElement.dataset.save), 'm1');

  // And the stop is where it was, for who comes back to it.
  await page.run((s) => document.querySelector(s).focus(), at('in m2'));
  await page.run(() => document.getElementById('text').focus());
  await page.run((who) => { window.engine.convs[who].at(-1).text = 'More, once again.'; window.updated(); }, leyla);
  await page.until((s) => document.querySelector(s).textContent.includes('once again'), at('in m4'));
  assert.deepEqual([await focused(page), await stops()], ['text', ['in m2']]);

  await page.run((s) => document.querySelector(s).focus(), at('out m2'));
  await page.key('Delete');
  assert.ok(await open(page));
  // While it asks about one, no other takes its place.
  await page.run((s) => document.querySelector(s).dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', bubbles: true })), at('in m1'));
  assert.equal(await page.text('#delete-what'), 'Thank you.\nAll of it?');
  await page.key('Escape');
  await page.until((k) => document.activeElement.dataset.key === k, 'out m2');
  // Asked again before the page heard that the first question closed.
  await page.key('Delete');
  await page.key('Escape');
  await page.run((s) => {
    const li = document.querySelector(s);
    const press = () => li.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', bubbles: true }));
    press();
    document.getElementById('delete-dialog').close();
    press();
  }, at('out m2'));
  await loses(page, 'out', 'm2');
  await page.key('Tab', { shift: true });
  assert.equal(await focused(page), 'delete-me');
  await page.key('Enter');
  await page.until((k) => document.activeElement.dataset.key === k, 'out m3');
  assert.deepEqual(await calls(page, 'deleteForMe'), [['deleteForMe', leyla, 'm2', true]]);
  assert.deepEqual(page.faults, []);
});

test('a right click on a message asks too, and on selected text it does not', async (t) => {
  const page = await opened(t, talk);
  await page.press('button.person');
  await page.press(at('in m2'), { button: 'right' });
  await page.until(() => document.getElementById('delete-dialog').open);
  assert.equal(await page.text('#delete-what'), 'Here it is.');
  await page.key('Escape');
  // The focus goes back a moment after the question closed, and takes what is
  // selected with it.
  await page.until(() => document.activeElement.id === 'text');
  await page.run((s) => window.getSelection().selectAllChildren(document.querySelector(s + ' .text')), at('in m2'));
  await page.press(at('in m2') + ' .text', { button: 'right' });
  assert.ok(!await open(page));
  await page.press('.msg.system', { button: 'right' });
  assert.ok(!await open(page));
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
