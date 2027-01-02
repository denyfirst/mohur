// The admin pages in a real browser: the files the server serves, under its
// own content security policy, with the server's answers played here. What a
// press does is told by what the page then asks the server for and by what
// someone can see on it.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { after, before, test } from 'node:test';
import { openBrowser, serve } from '../testing/browser.mjs';

const root = path.resolve(import.meta.dirname, '..', '..');
const web = path.join(root, 'web');
const policy = /"Content-Security-Policy", "(default-src[^"]+)"/.exec(fs.readFileSync(path.join(root, 'internal/server/server.go'), 'utf8'))[1];
const now = Math.floor(Date.now() / 1000);

let browser;
before(async () => { browser = await openBrowser(); });
after(async () => { await browser?.close(); });

const org = { name: 'Alpha LLC', domain: 'alpha.example', server: 'mohur.alpha.example', record: 'v=mohur1', recordName: '_mohur.alpha.example', recordShort: [], dnsChecked: now };
const person = (username, name, more = {}) => ({ username, name, address: `${username}@alpha.example`, state: 'active', created: now - 9000, known: true, devices: [{ id: 1, label: 'LAPTOP', joined: now - 9000 }], partners: [], partnerDomains: [], removed: [], ...more });
const partner = (domain, name, state, more = {}) => ({ domain, name, state, people: [], theirs: 0, created: now - 9000, updated: now - 9000, since: now - 9000, ...more });
const codes = ['K7QM2XTA9PLC4WRB', 'H3NV8DZE5QYJ2KUF'];
const seed = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP';
const qr = ['1010', '0101', '1100', '0011'];

// opened is the admin pages at a path. The admin is signed in unless admin is
// empty. p.answers holds what the server says to each call, as a value or a
// function of what was sent; p.calls is what was sent to change something.
// lettersLate is how many milliseconds the page's own letters take to come.
async function opened(t, at = '/', { state = {}, answers = {}, lettersLate = 0, ...size } = {}) {
  const says = {
    state: { setup: false, admin: 'admin', look: '', recoveryLeft: 10, openReports: 0, org, ...state },
    people: [], 'people/left': [], partners: [], 'partners/choices': [], 'partners/access': { domain: 'beta.example', name: 'Beta', people: [] },
    reports: { reports: [], damaged: 0, mostOpen: 100 }, retention: { days: 0, eraseOnRemoval: false, choices: [0, 30, 90, 365] },
    certificate: null, backups: { available: true, command: 'sudo mohurd backup', keep: 14, count: 0 },
    updates: { running: 'v0.3.0', latest: 'v0.3.0', oldestApp: '0.3.0', available: true, checkedAt: now, daily: false, newer: false },
    ...answers,
  };
  const calls = [];
  const held = new Map();
  const site = await serve(async (req, url) => {
    if (!url.pathname.startsWith('/admin/api/')) {
      if (url.pathname.endsWith('.woff2')) await new Promise((r) => { setTimeout(r, lettersLate); });
      if (url.pathname.startsWith('/assets/')) return path.join(web, path.basename(url.pathname));
      return [200, { 'Content-Type': 'text/html; charset=utf-8', 'Content-Security-Policy': policy }, fs.readFileSync(path.join(web, 'index.html'))];
    }
    const name = url.pathname.slice('/admin/api/'.length);
    let sent = '';
    for await (const part of req) sent += part;
    if (req.method === 'POST') calls.push([name, JSON.parse(sent)]);
    const wait = held.get(name)?.shift();
    let say = says[name];
    if (typeof say === 'function') say = await say(sent ? JSON.parse(sent) : undefined);
    if (wait) await wait;
    const { status = 200, ...body } = say?.status ? say : { body: say };
    return [status, { 'Content-Type': 'application/json' }, JSON.stringify(status === 200 ? body.body ?? {} : body)];
  });
  const page = await browser.page(size);
  t.after(async () => {
    await page.close();
    await site.close();
  });
  const p = Object.assign(page, {
    answers: says,
    calls,
    // hold keeps the next answers to a call back until each is let go.
    hold(name) {
      let go;
      held.set(name, [...(held.get(name) || []), new Promise((r) => { go = r; })]);
      return go;
    },
    // still waits until the page asks the server for nothing.
    still: () => page.until(() => !('busy' in document.body.dataset) && !('loading' in document.body.dataset)),
    notice: (scope) => page.text(`#${scope} [data-notice], #${scope} [data-dialog-notice]`),
    // button presses a button of someone's or some partner's row.
    button: (row, words) => page.press(`li[data-test="${row}"] button`, { words }),
    // rows names each row by its bold words, for button.
    rows: () => page.run(() => { for (const li of document.querySelectorAll('li.row')) li.dataset.test = li.querySelector('strong').textContent; }),
    asked: () => page.until(() => document.getElementById('confirm-dialog').open).then(() => page.run(() => ({
      title: document.getElementById('confirm-title').textContent,
      text: document.getElementById('confirm-text').textContent,
      items: [...document.querySelectorAll('#confirm-list li')].map((li) => li.textContent),
      yes: document.getElementById('confirm-yes').textContent,
    }))),
    done: () => assert.deepEqual(page.faults, []),
  });
  await p.go(site.url + at);
  await p.still();
  return p;
}

// everything is all the page holds, also what nobody sees: its text, its
// attributes and what stands in its fields.
const everything = () => document.documentElement.outerHTML + '\n' + [...document.querySelectorAll('input, textarea')].map((e) => e.value).join('\n');
const holdsNone = async (p, secrets) => {
  const all = await p.run(everything);
  for (const s of secrets) for (const spelt of [s, s.match(/.{1,4}/g).join(' '), s.match(/.{1,4}/g).join('-')]) assert.ok(!all.includes(spelt), `the page still holds ${spelt}`);
  assert.equal(await p.run(() => document.querySelectorAll('.qr rect').length), 0, 'a QR code is still drawn');
};

test('a page is looked at and pressed only once its own letters have come, as they move what stands on it', async (t) => {
  const p = await opened(t, '/', { state: { setup: true }, lettersLate: 500 });
  assert.deepEqual(await p.run(() => [...document.fonts].map((f) => f.status)), ['loaded']);
  p.done();
});

test('an invite made before the domain record checks out says that no one can join with it yet (C18)', async (t) => {
  const p = await opened(t, '/people', { state: { org: { ...org, dnsChecked: 0 } } });
  await p.press('#invite-open');
  assert.ok(await p.seen('#invite-dns'));
  assert.equal(await p.text('#invite-dns'), 'Your domain record has not checked out yet, so no one can join with an invite until it does. Check it on the Domain page.');
  p.done();

  const q = await opened(t, '/people');
  await q.press('#invite-open');
  assert.ok(await q.seen('#invite-name'));
  assert.equal(await q.text('#invite-dns'), '');
  q.done();
});

test("what the admin's own sign-in needs stands under every page's heading and on the rail (C114)", async (t) => {
  const p = await opened(t, '/', { state: { codeFails: 3, recoveryLeft: 2 } });
  for (const page of ['people', 'partners', 'reports', 'domain', 'server', 'overview']) {
    await p.press(`.rail [data-page="${page}"]`);
    await p.still();
    assert.ok(await p.seen(`#page-${page} #alert-password`), page);
    assert.ok(await p.seen(`#page-${page} #alert-codes`), page);
  }
  assert.equal(await p.text('#alert-password-text'), 'Since your previous sign-in, your password came with 3 wrong authenticator codes. If they were not all yours, someone knows your password.');
  await p.press('#alert-password');
  await p.still();
  assert.ok(!await p.seen('#account-alerts'), 'the Account page shows it twice');
  assert.ok(await p.seen('#acct-password-note'));
  p.done();

  const last = 'That was your last recovery code. Set up a new authenticator now: it makes new codes, and within ten minutes of signing in it asks for no code.';
  for (const [state, codesSay, go, kind] of [
    [{ recoveryLeft: 10 }, null],
    [{ recoveryLeft: 4 }, null],
    [{ recoveryLeft: 3 }, 'Only 3 recovery codes are left. Make new ones before they run out.', 'Make new codes', 'warn'],
    [{ recoveryLeft: 1 }, 'Only 1 recovery code is left. Make new ones before they run out.', 'Make new codes', 'warn'],
    [{ recoveryLeft: 0 }, 'No recovery codes are left. If you lose your phone, only whoever runs the server can let you back in.', 'Make new codes', 'bad'],
    [{ recoveryLeft: 9, recoveryUsed: true }, 'You signed in with a recovery code, and 9 are left. If your phone is lost, set up a new authenticator, which makes new codes too.', 'Set up a new authenticator', 'warn'],
    [{ recoveryLeft: 0, recoveryUsed: true }, last, 'Set up a new authenticator', 'bad'],
  ]) {
    const q = await opened(t, '/reports', { state });
    assert.equal(await q.seen('#alert-codes'), Boolean(codesSay), JSON.stringify(state));
    assert.equal(await q.seen('#rail-account-warn'), Boolean(codesSay), JSON.stringify(state));
    assert.ok(!await q.seen('#alert-password'));
    if (!codesSay) continue;
    assert.deepEqual([await q.text('#alert-codes-text'), await q.text('#alert-codes-go')], [codesSay, go]);
    assert.deepEqual(await q.run(() => [document.getElementById('alert-codes').dataset.kind, document.getElementById('rail-account-warn').dataset.kind]), [kind, kind]);
    q.done();
  }
});

test('a press sends once, however often the button is pressed until the answer comes (C116)', async (t) => {
  const p = await opened(t, '/people', { answers: { 'people/invite': { invite: 'alpha.example/ABCD', expires: now + 9000 } } });
  await p.press('#invite-open');
  await p.type('#invite-name', 'Leyla Hasanova');
  assert.equal(await p.run(() => document.getElementById('invite-user').value), 'leyla');
  const go = p.hold('people/invite');
  await p.press('#invite-form [type=submit]', { times: 2 });
  await p.press('#invite-form [type=submit]');
  assert.equal(await p.run(() => document.querySelector('#invite-form [type=submit]').getAttribute('aria-disabled')), 'true');
  go();
  await p.until(() => !document.getElementById('invite-made').hidden);
  assert.deepEqual(p.calls, [['people/invite', { name: 'Leyla Hasanova', username: 'leyla', partners: [] }]]);
  assert.equal(await p.text('#invite-code'), 'alpha.example/ABCD');

  // The answer is over, so the next invite goes.
  await p.press('#invite-made [data-close]');
  await p.still();
  await p.press('#invite-open');
  await p.type('#invite-name', 'Murad');
  await p.press('#invite-form [type=submit]');
  await p.until(() => !document.getElementById('invite-made').hidden);
  assert.equal(p.calls.length, 2);
  await p.press('#invite-made [data-close]');

  // One that comes after its window closed says so on the page.
  await p.still();
  const late = p.hold('people/invite');
  await p.press('#invite-open');
  await p.type('#invite-name', 'Nigar');
  await p.press('#invite-form [type=submit]');
  await p.press('#invite-form [data-close]');
  late();
  await p.still();
  assert.match(await p.notice('page-people'), /^The invite for Nigar was made, but its window was closed before it could be shown\./);
  p.done();
});

test('an answer that comes as its window closes is told on the page (C116)', async (t) => {
  const p = await opened(t, '/people');
  // The browser tells of a closed window a moment later. Here it does so only
  // once the answer was shown.
  await p.run(() => {
    document.getElementById('invite-dialog').addEventListener('close', (ev) => { if (ev.isTrusted) ev.stopImmediatePropagation(); }, true);
  });
  for (const [say, words] of [
    [{ invite: 'alpha.example/ABCD', expires: now + 9000 }, /^The invite for Nigar was made, but its window was closed before it could be shown\./],
    [{ status: 409, error: 'nigar is taken.' }, /^nigar is taken\.$/],
  ]) {
    p.answers['people/invite'] = say;
    const late = p.hold('people/invite');
    await p.press('#invite-open');
    await p.type('#invite-name', 'Nigar');
    await p.press('#invite-form [type=submit]');
    await p.press('#invite-form [data-close]');
    late();
    await p.still();
    assert.match(await p.notice('page-people'), words);
    await p.run(() => { document.getElementById('invite-dialog').dispatchEvent(new Event('close')); });
  }
  assert.equal(p.calls.length, 2);
  p.done();
});

test('the second click of a double click presses nothing (C116)', async (t) => {
  const p = await opened(t, '/', { width: 390, height: 800 });
  // The button stays where it is, and each click opens or closes the menu: two
  // would leave it closed.
  const open = () => p.run(() => document.querySelector('.rail').hasAttribute('data-open'));
  await p.press('.menu-toggle', { times: 2 });
  assert.equal(await open(), true);
  await p.press('.menu-toggle');
  assert.equal(await open(), false);
  p.done();
});

test('a row does one thing at a time, and another row does not wait for it (C116)', async (t) => {
  const p = await opened(t, '/partners', { answers: {
    partners: [partner('beta.example', 'Beta', 'outgoing', { unanswered: true }), partner('gamma.example', 'Gamma', 'outgoing', { unanswered: true })],
    'partners/connect': { state: 'outgoing' },
  } });
  await p.rows();
  const go = p.hold('partners/connect');
  await p.button('Beta', 'Ask again');
  await p.button('Beta', 'Ask again');
  await p.button('Beta', 'Cancel');
  assert.equal(await p.notice('page-partners'), 'One moment: what you pressed before is still being done.');
  assert.ok(!await p.seen('#confirm-dialog'));
  await p.button('Gamma', 'Ask again');
  await p.until(() => document.querySelector('#page-partners [data-notice]').textContent.startsWith('Gamma is asked again.'));
  go();
  await p.until(() => document.querySelector('#page-partners [data-notice]').textContent.startsWith('Beta is asked again.'));
  assert.deepEqual(p.calls, [['partners/connect', { domain: 'beta.example' }], ['partners/connect', { domain: 'gamma.example' }]]);
  p.done();
});

test('a page forgets what it said when it is left, and signing in returns to the page that was open (C117)', async (t) => {
  const p = await opened(t, '/domain', { answers: { 'domain/check': { ok: false, problem: 'No record was found.' } } });
  await p.press('#dom-check');
  await p.until(() => document.querySelector('#page-domain [data-notice]').textContent);
  await p.press('.rail [data-page="partners"]');
  await p.press('.rail [data-page="domain"]');
  assert.equal(await p.notice('page-domain'), '');

  // The session ends while the page is open: a press says so, and signing in
  // comes back to it.
  const signedIn = p.answers.state;
  p.answers.state = { setup: false };
  p.answers['domain/check'] = { status: 401, error: 'Sign in again.' };
  await p.press('#dom-check');
  await p.until(() => !document.getElementById('signin').hidden);
  await p.still();
  assert.equal(await p.notice('signin'), 'Sign in again. What you pressed last was not done.');
  const signIn = async () => {
    p.answers.state = signedIn;
    await p.type('#signin-user', 'admin');
    await p.type('#signin-password', 'a password for this test');
    await p.press('#signin-step-1 [type=submit]');
    await p.type('#signin-code', '123456');
    await p.until(() => !document.getElementById('workspace').hidden);
    await p.still();
    return p.run(() => location.pathname);
  };
  assert.equal(await signIn(), '/domain');
  assert.ok(await p.seen('#page-domain'));

  // Whoever signs in after someone signed out starts at the overview.
  p.answers.state = { setup: false };
  await p.press('#signout');
  await p.until(() => !document.getElementById('signin').hidden);
  await p.still();
  assert.equal(await p.notice('signin'), '');
  assert.equal(await signIn(), '/');
  p.done();

  // A page asked for without a session is the one opened after it.
  const q = await opened(t, '/reports', { state: { admin: '' } });
  assert.equal(await q.run(() => location.pathname), '/signin');
  q.answers.state = signedIn;
  await q.type('#signin-user', 'admin');
  await q.type('#signin-password', 'a password for this test');
  await q.press('#signin-step-1 [type=submit]');
  await q.type('#signin-code', '123456');
  await q.until(() => !document.getElementById('page-reports').hidden);
  assert.equal(await q.run(() => location.pathname), '/reports');
  q.done();
});

test('setup asked for its code again keeps what was typed, and leaves no secret on the page once done (C119, C121, C180)', async (t) => {
  let shown = 0;
  let fails = true;
  const p = await opened(t, '/', { state: { setup: true }, answers: {
    'setup/start': () => ({ qr, seed: shown++ ? seed : seed.replaceAll('J', 'K') }),
    'setup/finish': () => {
      if (!fails) return { recovery: codes };
      fails = false;
      return { status: 403, error: 'Enter the setup code again.', again: true };
    },
  } });
  const typed = { orgName: 'Alpha LLC', domain: 'alpha.example', server: 'office.alpha.example', username: 'boss', password: 'a password for this test' };
  await p.type('#setup-code-input', 'FIRST-SETUP-CODE');
  await p.press('#setup-code-form [type=submit]');
  await p.until(() => !document.getElementById('setup-details').hidden);
  assert.ok(await p.run(() => document.querySelectorAll('#setup-qr rect').length > 0));
  for (const [id, name] of [['org', 'orgName'], ['domain', 'domain'], ['server', 'server'], ['user', 'username'], ['password', 'password']]) await p.type(`#setup-${id}`, typed[name]);
  await p.type('#setup-totp', '111222');
  await p.press('#setup-form [type=submit]');
  await p.until(() => !document.getElementById('setup-code').hidden);
  assert.equal(await p.notice('setup'), 'Enter the setup code again.');
  assert.ok(!await p.seen('#setup-details'));
  // The key that was shown is gone, and so is its code; the rest stays.
  await holdsNone(p, [seed.replaceAll('J', 'K'), 'FIRST-SETUP-CODE', '111222']);

  await p.type('#setup-code-input', 'NEXT-SETUP-CODE');
  await p.press('#setup-code-form [type=submit]');
  await p.until(() => !document.getElementById('setup-details').hidden);
  assert.equal(await p.text('#setup-seed'), seed.match(/.{1,4}/g).join(' '));
  assert.deepEqual(await p.run(() => Object.fromEntries(new FormData(document.getElementById('setup-form')))), { ...typed, totp: '' });
  await p.type('#setup-totp', '333444');
  await p.press('#setup-form [type=submit]');
  await p.until(() => !document.getElementById('setup-recovery').hidden);
  assert.deepEqual(p.calls.at(-1), ['setup/finish', { ...typed, totp: '333444', code: 'NEXT-SETUP-CODE' }]);
  assert.equal(await p.text('#recovery-list'), 'K7QM-2XTA-9PLC-4WRB\nH3NV-8DZE-5QYJ-2KUF');

  p.answers.state = { setup: false, admin: 'boss', recoveryLeft: 10, org: { ...org, dnsChecked: 0 } };
  await p.press('#recovery-done');
  await p.until(() => !document.getElementById('page-domain').hidden);
  await holdsNone(p, [...codes, seed, 'NEXT-SETUP-CODE', typed.password, '333444']);
  p.done();
});

test('a reset asked for its code again keeps the password, and leaves no secret on the page once done (C119, C121, C180)', async (t) => {
  let fails = true;
  const password = 'another password for this test';
  const p = await opened(t, '/reset', { state: { admin: '' }, answers: {
    'reset/start': { admin: 'boss', qr: null, seed },
    'reset/finish': () => {
      if (!fails) return { recovery: codes };
      fails = false;
      return { status: 403, error: 'Enter the reset code again.', again: true };
    },
  } });
  await p.type('#reset-code-input', 'FIRST-RESET-CODE');
  await p.press('#reset-code-form [type=submit]');
  await p.until(() => !document.getElementById('reset-details').hidden);
  // No QR code could be drawn: the key is there to type (C112).
  assert.ok(!await p.seen('#reset-qr'));
  assert.equal(await p.text('#reset-seed'), seed.match(/.{1,4}/g).join(' '));
  await p.type('#reset-password', password);
  await p.type('#reset-totp', '111222');
  await p.press('#reset-form [type=submit]');
  await p.until(() => !document.getElementById('reset-code').hidden);
  await holdsNone(p, [seed, 'FIRST-RESET-CODE', '111222']);

  await p.type('#reset-code-input', 'NEXT-RESET-CODE');
  await p.press('#reset-code-form [type=submit]');
  await p.until(() => !document.getElementById('reset-details').hidden);
  await p.type('#reset-totp', '333444');
  await p.press('#reset-form [type=submit]');
  await p.until(() => !document.getElementById('reset-recovery').hidden);
  assert.deepEqual(p.calls.at(-1), ['reset/finish', { username: 'boss', password, totp: '333444', code: 'NEXT-RESET-CODE' }]);
  p.answers.state = { setup: false, admin: 'boss', recoveryLeft: 10, org };
  await p.press('#reset-done');
  await p.until(() => !document.getElementById('page-overview').hidden);
  await holdsNone(p, [...codes, seed, 'NEXT-RESET-CODE', password, '333444']);
  p.done();
});

test('signing out leaves no secret of the Account page or the sign-in on the page (C119, C180)', async (t) => {
  let proved = false;
  const password = 'the password for this test';
  const p = await opened(t, '/', { state: { admin: '' }, answers: {
    signout: {}, signin: { admin: 'admin' },
    'account/confirm': () => { proved = true; return {}; },
    'account/authenticator': () => (proved ? { qr, seed } : { status: 428, error: 'Confirm it is you first.' }),
    'account/authenticator/finish': { recovery: codes, ended: 0 },
  } });
  await p.type('#signin-user', 'admin');
  await p.type('#signin-password', password);
  await p.press('#signin-step-1 [type=submit]');
  p.answers.state = { setup: false, admin: 'admin', recoveryLeft: 10, org };
  await p.type('#signin-code', '555666');
  await p.until(() => !document.getElementById('workspace').hidden);
  await holdsNone(p, [password, '555666']);

  await p.press('.rail [data-page="account"]');
  await p.press('#acct-app-open');
  await p.type('#proof-password', password);
  await p.type('#proof-code', '777888');
  await p.until(() => document.getElementById('app-dialog').open);
  const open = await p.run(everything);
  for (const s of [password, '777888']) assert.ok(!open.includes(s), `the page still holds ${s}`);
  await p.type('#app-totp', '999000');
  await p.press('#app-form [type=submit]');
  await p.until(() => document.getElementById('codes-dialog').open);
  assert.equal(await p.text('#codes-list'), 'K7QM-2XTA-9PLC-4WRB\nH3NV-8DZE-5QYJ-2KUF');
  // The window that showed the key empties itself a moment after it closed.
  await p.until(() => !document.getElementById('app-seed').textContent);
  await holdsNone(p, [seed, '999000', password]);
  await p.press('#codes-dialog [data-close]');
  p.answers.state = { setup: false };
  await p.press('#signout');
  await p.until(() => !document.getElementById('signin').hidden);
  await holdsNone(p, [...codes, seed, password, '555666', '777888', '999000']);
  p.done();
});

test('the question before a partner goes says what goes with it, and only a yes sends anything (C123)', async (t) => {
  const waits = (n) => `Messages and files that still wait here for ${n} are deleted.`;
  const again = (n) => `Who here can write with ${n} is forgotten. If you connect again, you choose them again.`;
  const stay = "Conversations stay on everyone's computers.";
  const p = await opened(t, '/partners', { answers: {
    partners: [partner('a.example', 'Asks', 'incoming'), partner('b.example', 'Asked', 'outgoing'), partner('c.example', 'Changed', 'key-changed'), partner('d.example', 'Works', 'connected')],
    'partners/remove': {},
  } });
  for (const [name, domain, state, button, title, text, items] of [
    ['Asks', 'a.example', 'incoming', 'Decline', 'Decline: Asks?', 'a.example cannot ask to connect again for 30 days. You can still connect to Asks yourself.', []],
    ['Asked', 'b.example', 'outgoing', 'Cancel', 'Cancel request: Asked?', 'Your request to Asked is taken back. You can ask again later.', [waits('Asked'), again('Asked')]],
    ['Changed', 'c.example', 'key-changed', 'Remove', 'Remove: Changed?', 'The connection with Changed ends, and its new key is not accepted. Connecting again later takes both admins.', [waits('Changed'), again('Changed'), stay]],
    ['Works', 'd.example', 'connected', 'Disconnect', 'Disconnect: Works?', 'People at Alpha LLC and Works can no longer write to each other. Connecting again later takes both admins.', [waits('Works'), again('Works'), stay]],
  ]) {
    await p.rows();
    await p.button(name, button);
    assert.deepEqual(await p.asked(), { title, text, items, yes: title.split(':')[0] });
    await p.press('#confirm-dialog [data-close]');
    await p.until(() => !document.querySelector('li[data-running]'));
    await p.button(name, button);
    await p.asked();
    await p.key('Escape');
    await p.until(() => !document.querySelector('li[data-running]'));
    assert.deepEqual(p.calls, [], `${name}: something was sent without a yes`);
    await p.button(name, button);
    await p.asked();
    await p.press('#confirm-yes');
    await p.until(() => !document.querySelector('li[data-running]'));
    await p.still();
    assert.deepEqual(p.calls.splice(0), [['partners/remove', { domain, state }]]);
  }
  p.done();
});

test('a question that comes while another is open does not take its place (F27)', async (t) => {
  const p = await opened(t, '/people', { answers: { people: [person('aylin', 'Aylin')], 'people/remove': { left: true }, 'account/recovery': { recovery: codes, ended: 0 } } });
  await p.rows();
  // Aylin's record comes late: the admin has gone on by then, and reads
  // another question.
  const late = p.hold('people');
  await p.button('Aylin', 'Remove');
  await p.press('.rail [data-page="account"]');
  await p.press('#acct-codes-open');
  const other = await p.asked();
  assert.equal(other.title, 'Make new recovery codes?');
  late();
  await p.until(() => !document.querySelector('li[data-running]'));
  await p.still();
  assert.deepEqual(await p.asked(), other);
  await p.press('#confirm-yes');
  await p.until(() => document.getElementById('codes-dialog').open);
  assert.deepEqual(p.calls.splice(0), [['account/recovery', {}]]);
  await p.press('#codes-dialog [data-close]');

  // The row waits for nothing, and asks when it is pressed again.
  await p.press('.rail [data-page="people"]');
  await p.still();
  await p.rows();
  await p.button('Aylin', 'Remove');
  assert.equal((await p.asked()).title, 'Remove Aylin?');
  await p.press('#confirm-yes');
  await p.until(() => !document.querySelector('li[data-running]'));
  await p.still();
  assert.deepEqual(p.calls, [['people/remove', { username: 'aylin', withdraw: false, erase: false }]]);
  p.done();
});

test('the menu of a narrow window opens, closes with the page it leads to, and its button says which (C127)', async (t) => {
  const p = await opened(t, '/', { width: 390, height: 800 });
  const expanded = () => p.run(() => document.querySelector('.menu-toggle').getAttribute('aria-expanded'));
  const link = '.rail [data-page="reports"]';
  assert.deepEqual([await expanded(), await p.seen(link)], ['false', false]);
  await p.press('.menu-toggle');
  assert.deepEqual([await expanded(), await p.seen(link)], ['true', true]);
  await p.press('.menu-toggle');
  assert.deepEqual([await expanded(), await p.seen(link)], ['false', false]);
  await p.press('.menu-toggle');
  await p.press(link);
  await p.until(() => !document.getElementById('page-reports').hidden);
  assert.deepEqual([await expanded(), await p.seen(link)], ['false', false]);
  p.done();
});

test('when GitHub names an older release, the page gives lines that upgrade a server that has Mohur (F26)', async (t) => {
  const updates = { running: 'v0.4.0', oldestApp: '0.3.0', available: true, checkedAt: now, daily: false, older: 'v0.3.0', release: '', command: 'sudo mohurd upgrade' };
  const p = await opened(t, '/server', { answers: { updates: { ...updates, latest: 'v0.5.0', newer: true } } });
  assert.equal(await p.notice('page-server'), 'GitHub named v0.3.0 as the latest release, but v0.5.0 is out. Releases are never taken back, so someone may be keeping updates from this server. '
    + 'If a later check says the same, upgrade by hand: on the server, run the install lines with V=v0.5.0, all but the last, then sudo sh install.sh --binary="mohurd_${V}_linux_${A}"');
  p.done();
  const q = await opened(t, '/server', { answers: { updates: { ...updates, latest: 'v0.4.0', newer: false } } });
  assert.equal(await q.notice('page-server'), 'GitHub named v0.3.0 as the latest release, but this server runs v0.4.0. Releases are never taken back, so someone may be keeping updates from this server.');
  q.done();

  // The guide says the same line, and the script takes it on such a server:
  // it refuses the last install line there, which names the server.
  const guide = fs.readFileSync(path.join(root, 'docs/INSTALL.md'), 'utf8');
  const line = 'sudo sh install.sh --binary="mohurd_${V}_linux_${A}"';
  assert.ok(guide.includes(`\n${line}\n`));
  assert.ok(guide.includes(`\n${line} --server="\${SERVER}"\n`), 'the last install line is another now');
});
