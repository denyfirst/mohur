// Mohur admin pages. One document; this script shows the view for the path
// and talks to /admin/api. Text from the server is always set as text.

const $ = (id) => document.getElementById(id);
let state = {};
let setupCode = '';
let resetCode = '';
// wanted is the page to open after signing in: the one asked for without a
// session, or the one open when the session ended (C117).
let wanted = '/';
// asking counts the calls under way.
let asking = 0;

async function api(path, body) {
  const init = { method: body === undefined ? 'GET' : 'POST', headers: { 'X-Mohur': '1' }, credentials: 'same-origin' };
  if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  asking++;
  document.body.dataset.busy = '';
  try {
    const res = await fetch('/admin/api/' + path, init).catch(() => {
      throw new Error(body === undefined ? 'The server did not answer. Try again.'
        : 'The server did not answer, so this may have been done or not. Load the page again to see how things are.');
    });
    const data = await res.json().catch(() => ({}));
    if (res.status === 401 && path !== 'signin') {
      // The session ended: nothing stays open over the pages, and the
      // sign-in page says why.
      for (const d of document.querySelectorAll('dialog[open]')) d.close();
      await load();
      const e = new Error((data.error || 'Sign in again.') + (body === undefined ? '' : ' What you pressed last was not done.'));
      notice($('signin'), e.message, 'bad');
      e.status = res.status;
      throw e;
    }
    if (!res.ok) {
      const e = new Error(data.error || 'Something went wrong. Try again.');
      e.again = data.again === true;
      e.stale = data.stale === true;
      e.status = res.status;
      throw e;
    }
    return data;
  } finally {
    if (--asking === 0) delete document.body.dataset.busy;
  }
}

// ── One press, one action ────────────────────────────────────────────────

// running holds what is under way, by the place it was started from: a form, a
// button, or a row of a page. Until it ends, the same place starts nothing
// more, so nothing is sent twice (C116).
const running = new Map();

// once runs act unless something of the same place still runs. act is given a
// function that says whether its place still waits for the answer: no longer
// once its dialog closed, or what it asked about was changed. The dialog itself
// is looked at, as the browser tells of a closed one a moment later, and an
// answer that came in between would be shown where nobody sees it.
async function once(place, act) {
  if (running.has(place)) return;
  const run = {};
  const d = place instanceof Element ? place.closest('dialog') : null;
  running.set(place, run);
  mark(place, true);
  try {
    await act(() => running.get(place) === run && (!d || d.open));
  } finally {
    if (running.get(place) === run) letGo(place);
  }
}

// letGo has place wait for nothing any more, so it can start anew.
function letGo(place) {
  running.delete(place);
  mark(place, false);
}

// showDialog opens a dialog, whose form then waits for nothing pressed when it
// was open before. The browser tells of a closed dialog a moment later, which
// can be after it is open again for someone else.
function showDialog(d) {
  if (d.open) return;
  for (const f of d.querySelectorAll('form')) letGo(f);
  d.showModal();
}

// mark shows on a form's button, or the button itself, that it is at work. It
// is not disabled, which would take the keyboard's place on the page away.
function mark(place, on) {
  if (!(place instanceof Element)) return;
  const b = place.matches('form') ? place.querySelector('[type=submit]') : place;
  if (on) b.setAttribute('aria-disabled', 'true'); else b.removeAttribute('aria-disabled');
}

// onForm runs act at each submit of a form, once at a time.
function onForm(id, act) {
  $(id).addEventListener('submit', (ev) => {
    ev.preventDefault();
    once($(id), act);
  });
}

// onButton runs act at each press of a button, once at a time.
function onButton(id, act) {
  $(id).addEventListener('click', () => once($(id), act));
}

const waitWords = 'One moment: what you pressed before is still being done.';

// onRow makes the click of a button in a row of a page: act runs with what
// was said before cleared, one thing at a time for each row.
function onRow(page, row, act) {
  return async (ev) => {
    const section = $('page-' + page);
    const place = page + ' ' + row;
    if (running.has(place)) {
      notice(section, waitWords, 'warn');
      return;
    }
    const li = ev.currentTarget.closest('li');
    notice(section, '');
    li.dataset.running = '';
    await once(place, () => tryOn(page, act));
    delete li.dataset.running;
    if (section.querySelector('[data-notice]').textContent === waitWords) notice(section, '');
  };
}

// tryOn runs act on a page with a list. When it cannot, the page shows the
// list as it is now and says why; when the session ended, the sign-in page has
// said so.
async function tryOn(page, act) {
  try {
    await act();
  } catch (e) {
    if (e.status === 401) return;
    await { people, partners, reports }[page]().catch(() => {});
    notice($('page-' + page), e.message, e.stale ? 'warn' : 'bad');
  }
}

// newest is for what reads a list and then draws it: the function it gives
// says whether no reading of the same list began since, so an older answer
// that comes late never replaces a newer one.
const readings = {};
function newest(list) {
  const n = readings[list] = (readings[list] || 0) + 1;
  return () => readings[list] === n;
}

function notice(scope, text, kind) {
  const el = scope.querySelector('[data-notice], [data-dialog-notice]');
  if (!el) return;
  el.textContent = text || '';
  if (kind) el.dataset.kind = kind; else delete el.dataset.kind;
}

function el(tag, attrs = {}, ...children) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') n.className = v;
    else if (k.startsWith('data-') || k.startsWith('aria-') || k === 'type' || k === 'href') n.setAttribute(k, v);
    else n[k] = v;
  }
  for (const c of children) if (c !== null && c !== undefined) n.append(c);
  return n;
}

function pill(text, kind) { return el('span', { class: 'pill', 'data-kind': kind }, text); }

// initials gives one or two capital letters for a name.
function initials(name) {
  return name.trim().split(/\s+/).filter(Boolean).map((w) => [...w][0]).join('').slice(0, 2).toUpperCase() || '?';
}

// glyph draws one of the symbols in index.html.
function glyph(id) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('class', 'glyph');
  svg.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(ns, 'use');
  use.setAttribute('href', '#' + id);
  svg.append(use);
  return svg;
}

// copyButton makes a small Copy button for the output with this id.
function copyButton(id) {
  return el('button', { type: 'button', class: 'secondary small copy', 'data-copy': id }, glyph('i-copy'), el('span', {}, 'Copy'));
}

// ── Look: light or dark ──────────────────────────────────────────────────
// The scheme follows the system until the admin picks one. The choice is
// kept with the admin account on the server, which writes it on <html>, so
// the page arrives drawn in it.

const root = document.documentElement;

function showLook() {
  const look = root.dataset.theme || '';
  for (const b of document.querySelectorAll('.look-button')) b.setAttribute('aria-pressed', String(b.dataset.look === look));
}

function setLook(look) {
  if (look === 'light' || look === 'dark') root.dataset.theme = look; else delete root.dataset.theme;
  showLook();
}

// fillCipher fills each .cipher with random bytes in hex: what an encrypted
// message looks like to this server. Ornament only; nothing is kept.
function fillCipher() {
  for (const box of document.querySelectorAll('.cipher')) {
    const bytes = crypto.getRandomValues(new Uint8Array(1600));
    let text = '';
    for (let i = 0; i < bytes.length; i += 2) text += bytes[i].toString(16).padStart(2, '0') + bytes[i + 1].toString(16).padStart(2, '0') + ' ';
    box.textContent = text;
  }
}

// ── Codes ────────────────────────────────────────────────────────────────
// Six boxes follow one field: digits only, the next box lit. Where a code
// signs in ([data-code]), the form goes as the sixth digit arrives, typed,
// pasted or filled in, and a letter turns the boxes into one plain field for
// a recovery code, as the switch under them does. Setup and reset keep their
// own button. As in Keybash.

function codeMode(holder, mode) {
  const field = holder.querySelector('.code-boxes > input');
  holder.dataset.code = mode;
  field.inputMode = mode === 'recovery' ? 'text' : 'numeric';
  clearCode(field);
}

function clearCode(field) {
  field.value = '';
  field.parentElement.dataset.filled = '0';
}

// showKey puts a new authenticator key on the setup or reset page, with its
// QR code when the server could draw one, and on its own to type when not
// (C112).
function showKey(step, res) {
  const qr = $(step + '-qr');
  const rows = Array.isArray(res.qr) ? res.qr : [];
  if (rows.length) drawQR(qr, rows); else qr.replaceChildren();
  qr.toggleAttribute('hidden', !rows.length);
  for (const el of $(step + '-details').querySelectorAll('[data-qr]')) el.hidden = !rows.length;
  for (const el of $(step + '-details').querySelectorAll('[data-no-qr]')) el.hidden = rows.length > 0;
  qr.parentElement.querySelector('.seed-label').textContent = rows.length ? 'Cannot scan it? Type this key:' : 'Type this key into your authenticator app:';
  $(step + '-seed').textContent = res.seed.match(/.{1,4}/g).join(' ');
}

// backToCode shows a setup or reset step's code card again when the server
// needs the code once more, keeping what was typed below (C121). The key
// shown goes: a new one comes with the code.
function backToCode(step) {
  if (step === 'setup') setupCode = ''; else resetCode = '';
  $(step + '-qr').replaceChildren();
  $(step + '-seed').textContent = '';
  clearCode($(step + '-totp'));
  $(step + '-details').hidden = true;
  $(step + '-code').hidden = false;
  $(step + '-code-input').value = '';
  $(step + '-code-input').focus();
}

// forgetSecrets empties what setup and a reset put on the page: the codes
// entered, the new password, the authenticator key and its QR code, and the
// recovery codes. It runs when either is done and on signing out, so none
// of it stays in an open tab (C119, C180).
function forgetSecrets() {
  setupCode = '';
  resetCode = '';
  for (const f of ['setup-code-form', 'setup-form', 'reset-code-form', 'reset-form']) $(f).reset();
  for (const step of ['setup', 'reset']) {
    clearCode($(step + '-totp'));
    $(step + '-qr').replaceChildren();
    $(step + '-seed').textContent = '';
    $(step + '-code').hidden = false;
    $(step + '-details').hidden = true;
  }
  for (const id of ['recovery-list', 'reset-recovery-list']) $(id).textContent = '';
  $('setup-recovery').hidden = true;
  $('reset-recovery').hidden = true;
  delete $('setup-server').dataset.touched;
  for (const f of ['proof-form', 'password-form', 'app-form']) $(f).reset();
  forgetAccountKey();
  $('codes-list').textContent = '';
}

// forgetAccountKey empties the Account page's new authenticator key.
function forgetAccountKey() {
  clearCode($('app-totp'));
  $('app-qr').replaceChildren();
  $('app-seed').textContent = '';
}

// inYear gives the year to say with a date: none for this one.
function inYear(d) {
  return d.getFullYear() === new Date().getFullYear() ? {} : { year: 'numeric' };
}

// when says a date and time, such as 3 Dec, 14:05.
function when(unix) {
  const d = new Date(unix * 1000);
  return d.toLocaleString(undefined, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', ...inYear(d) });
}

// shortDay says a date, such as 3 Dec.
function shortDay(unix) {
  const d = new Date(unix * 1000);
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', ...inYear(d) });
}

// showCodes lists recovery codes one to an element, in groups of four, so
// they can stand in columns; Copy still gives one code to a line.
function showCodes(out, recovery) {
  out.replaceChildren(...recovery.flatMap((c, i) => [i ? '\n' : '', el('span', {}, c.match(/.{1,4}/g).join('-'))]));
}

function drawQR(svg, rows) {
  svg.replaceChildren();
  const n = rows.length;
  svg.setAttribute('viewBox', `-2 -2 ${n + 4} ${n + 4}`);
  const ns = 'http://www.w3.org/2000/svg';
  rows.forEach((row, y) => {
    for (let x = 0; x < row.length; x++) {
      if (row[x] !== '1') continue;
      const r = document.createElementNS(ns, 'rect');
      r.setAttribute('x', x); r.setAttribute('y', y); r.setAttribute('width', 1.02); r.setAttribute('height', 1.02);
      svg.append(r);
    }
  });
}

// ── Views ────────────────────────────────────────────────────────────────

const pages = { '/': 'overview', '/people': 'people', '/partners': 'partners', '/reports': 'reports', '/domain': 'domain', '/server': 'server', '/account': 'account' };

function showOnly(id) {
  for (const v of ['setup', 'signin', 'reset', 'workspace']) $(v).hidden = v !== id;
  delete document.body.dataset.loading;
}

async function load() {
  state = await api('state');
  if (state.setup) {
    showOnly('setup');
    if (location.pathname !== '/setup') history.replaceState(null, '', '/setup');
    return;
  }
  if (!state.admin) {
    if (pages[location.pathname]) wanted = location.pathname;
    if (location.pathname === '/reset') {
      showOnly('reset');
      if (!$('reset-code').hidden) $('reset-code-input').focus();
      return;
    }
    showOnly('signin');
    if (location.pathname !== '/signin') history.replaceState(null, '', '/signin');
    $('signin-user').focus();
    return;
  }
  showOnly('workspace');
  if ('look' in state) setLook(state.look);
  if (!pages[location.pathname]) history.replaceState(null, '', state.org && !state.org.dnsChecked ? '/domain' : '/');
  $('rail-org-name').textContent = state.org ? state.org.name : '';
  $('rail-org-domain').textContent = state.org ? state.org.domain : '';
  $('rail-org-mono').textContent = state.org ? initials(state.org.name).slice(0, 1) : '';
  $('rail-admin').textContent = state.admin;
  $('rail-admin-mono').textContent = initials(state.admin).slice(0, 1);
  // Password managers fill the Account page's forms for this name.
  for (const f of document.querySelectorAll('[data-admin-name]')) f.defaultValue = state.admin;
  badges();
  await route();
}

// badges shows on the rail, and under every page's heading, what waits for
// the admin.
function badges() {
  $('rail-domain-warn').hidden = Boolean(state.org && state.org.dnsChecked);
  requests(state.waitingPartners || 0);
  openReports(state.openReports || 0);
  showUpdate(state.newerRelease || '');
  showCertificate(state.certificate);
  showAccountAlerts();
}

// refresh reads again what waits for the admin: at every page opened, each
// minute while the window is looked at, and when it is looked at again (C118).
// The lists stay as they are, so no row moves under the pointer. A session
// that ended shows at the next thing pressed.
async function refresh() {
  if (!state.admin || document.hidden) return;
  const now = await api('state').catch(() => null);
  if (!now || !state.admin || now.admin !== state.admin) return;
  state = now;
  badges();
}

// openMenu opens or closes the rail's menu on a narrow window, and its
// button says which (C127).
function openMenu(open) {
  document.querySelector('.rail').toggleAttribute('data-open', open);
  document.querySelector('.menu-toggle').setAttribute('aria-expanded', String(open));
}

async function route() {
  const page = pages[location.pathname] || 'overview';
  // What a page said the last time it was open is over (C117).
  notice($('page-' + page), '');
  for (const p of Object.values(pages)) $('page-' + p).hidden = p !== page;
  for (const a of document.querySelectorAll('.rail [data-page]')) {
    if (a.dataset.page === page) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  }
  // What the admin's own sign-in needs stands under every page's heading;
  // the Account page shows it in its own rows.
  const alerts = $('account-alerts');
  $('page-' + page).querySelector('header').after(alerts);
  alerts.hidden = page === 'account';
  openMenu(false);
  document.title = (page === 'overview' ? 'Overview' : page[0].toUpperCase() + page.slice(1)) + ' · Mohur';
  try {
    if (page === 'overview') await overview();
    if (page === 'people') await people();
    if (page === 'partners') await partners();
    if (page === 'reports') await reports();
    if (page === 'domain') domain();
    if (page === 'server') await server();
    if (page === 'account') account();
  } catch (e) {
    notice($('page-' + page), e.message, 'bad');
  }
}

// ── Account: the admin's own sign-in (C114) ─────────────────────────────

// wrongCodesWords tells of wrong authenticator codes that came with the
// admin's password, at the sign-in page or a confirm.
function wrongCodesWords(n) {
  return n === 1
    ? 'Since your previous sign-in, your password came with a wrong authenticator code. If it was not yours, someone knows your password.'
    : `Since your previous sign-in, your password came with ${n} wrong authenticator codes. If they were not all yours, someone knows your password.`;
}

// codesAlert says what the recovery codes left call for: the words, the
// link's words and how urgent it is, or null when nothing.
function codesAlert(left, used) {
  if (used && left === 0) return ['That was your last recovery code. Set up a new authenticator now: it makes new codes, and within ten minutes of signing in it asks for no code.', 'Set up a new authenticator', 'bad'];
  if (used) return [`You signed in with a recovery code, and ${left === 1 ? '1 is' : left + ' are'} left. If your phone is lost, set up a new authenticator, which makes new codes too.`, 'Set up a new authenticator', 'warn'];
  if (left === 0) return ['No recovery codes are left. If you lose your phone, only whoever runs the server can let you back in.', 'Make new codes', 'bad'];
  if (left <= 3) return [`Only ${left === 1 ? '1 recovery code is' : left + ' recovery codes are'} left. Make new ones before they run out.`, 'Make new codes', 'warn'];
  return null;
}

// showAccountAlerts marks what the admin's own sign-in needs: under each
// page's heading, and on the rail beside the admin's name.
function showAccountAlerts() {
  const fails = state.codeFails || 0;
  const codes = codesAlert(state.recoveryLeft || 0, Boolean(state.recoveryUsed));
  $('alert-password').hidden = !fails;
  $('alert-password-text').textContent = fails ? wrongCodesWords(fails) : '';
  $('alert-codes').hidden = !codes;
  $('alert-codes-text').textContent = codes ? codes[0] : '';
  $('alert-codes-go').textContent = codes ? codes[1] : '';
  $('alert-codes').dataset.kind = codes ? codes[2] : '';
  const dot = $('rail-account-warn');
  dot.hidden = !fails && !codes;
  dot.dataset.kind = fails || (codes && codes[2] === 'bad') ? 'bad' : 'warn';
  dot.title = fails ? 'Wrong codes came with your password' : codes ? 'Your recovery codes need you' : '';
}

// account draws the Account page: each way of signing in, with what it
// needs now.
function account() {
  const fails = state.codeFails || 0;
  const left = state.recoveryLeft || 0;
  const used = Boolean(state.recoveryUsed);
  $('acct-title').textContent = state.admin;
  $('acct-password').toggleAttribute('data-attention', fails > 0);
  $('acct-password-note').hidden = !fails;
  $('acct-password-note').textContent = fails ? wrongCodesWords(fails) + ' Change it now.' : '';
  $('acct-password-note').dataset.kind = 'bad';
  $('acct-app').toggleAttribute('data-attention', used);
  $('acct-app-note').hidden = !used;
  $('acct-app-note').dataset.kind = left === 0 ? 'bad' : 'warn';
  $('acct-app-note').textContent = !used ? '' : left === 0
    ? 'That was your last recovery code. Set up a new authenticator now: within ten minutes of signing in it asks for no code.'
    : 'You signed in with a recovery code. If your phone is lost, set up a new authenticator: it makes new recovery codes too.';
  const kind = left === 0 ? 'bad' : left <= 3 ? 'warn' : 'good';
  $('acct-codes').toggleAttribute('data-attention', left <= 3);
  $('acct-pips').dataset.kind = kind;
  $('acct-pips').replaceChildren(...Array.from({ length: 10 }, (_, i) => el('i', i < left ? { 'data-on': '' } : {})));
  $('acct-left').textContent = `${left} of 10 left`;
  $('acct-left').dataset.kind = kind;
}

// fresh sends a change to the admin's own sign-in. When the server wants
// the password and a code first (428), it asks for them and sends the
// change again. It returns null when the admin cancels.
async function fresh(path, body) {
  try {
    return await api(path, body);
  } catch (e) {
    if (e.status !== 428) throw e;
    if (!(await proveItIsYou())) return null;
    return api(path, body);
  }
}

// proveItIsYou asks for the password and a code, and is true once the
// server took them.
function proveItIsYou() {
  const d = $('proof-dialog');
  const form = $('proof-form');
  form.reset();
  codeMode(form, 'phone');
  notice(d, '');
  return new Promise((resolve) => {
    d.onclose = () => {
      form.reset();
      codeMode(form, 'phone');
      resolve(d.returnValue === 'yes');
    };
    d.returnValue = '';
    showDialog(d);
    $('proof-password').focus();
  });
}

// newAuthenticator shows a new authenticator key to add, a new one each
// time it runs; nothing changes until a code from it is entered.
async function newAuthenticator(why) {
  const d = $('app-dialog');
  try {
    const res = await fresh('account/authenticator', {});
    if (!res) return;
    showKey('app', res);
    clearCode($('app-totp'));
    notice(d, why || '', why ? 'warn' : undefined);
    showDialog(d);
    $('app-totp').focus();
  } catch (e) {
    if (d.open) notice(d, e.message, 'bad'); else notice($('page-account'), e.message, 'bad');
  }
}

// showNewCodes shows recovery codes that were just made, once, and says on
// the Account page what changed.
async function showNewCodes(codes, done, ended) {
  await load();
  const others = !ended ? '' : ended === 1 ? ' Another computer signed in as you was signed out.' : ` ${ended} other computers signed in as you were signed out.`;
  notice($('page-account'), done + others, 'good');
  if (!codes) return;
  showCodes($('codes-list'), codes);
  showDialog($('codes-dialog'));
}

// ── This server: version and updates ────────────────────────────────────

// showUpdate marks the rail and the overview when a newer release is out.
function showUpdate(latest) {
  state.newerRelease = latest;
  $('ov-update').hidden = !latest;
  $('ov-update-text').textContent = latest ? `Mohur ${latest} is out.` : '';
  markServer();
}

// showCertificate marks the rail and the overview when the server's
// certificate needs the admin: once it ends, no app and no partner connects,
// and until then nothing else shows it (C88).
function showCertificate(c) {
  state.certificate = c && c.attention ? c : undefined;
  const banner = $('ov-cert');
  banner.hidden = !state.certificate;
  if (state.certificate) {
    banner.dataset.kind = c.attention;
    $('ov-cert-text').textContent = certificateWords(c);
  }
  markServer();
}

// certificateWords says in a sentence or two what the certificate needs.
function certificateWords(c) {
  if (!c.until) return 'This server has no certificate yet, so no app or partner can connect.';
  const day = shortDay(c.until);
  if (c.ended) return `This server's certificate ended on ${day}, so no app or partner can connect.`;
  const then = 'After that no app or partner can connect.';
  if (c.auto && c.unkept && !c.problem) return "This server's new certificate is not kept in its database, so a restart is without it.";
  if (c.auto) return `This server could not renew its certificate, which ends on ${day}. ${then}`;
  if (c.problem) return `This server's changed certificate cannot be used. The one before it ends on ${day}. ${then}`;
  return `This server's certificate ends on ${day}. ${then}`;
}

// markServer shows on the rail that the Server page has something to do; the
// certificate comes before a release.
function markServer() {
  const c = state.certificate, dot = $('rail-update');
  dot.hidden = !c && !state.newerRelease;
  dot.dataset.kind = c ? c.attention : 'warn';
  dot.title = c ? "The server's certificate needs you" : 'A newer release is out';
}

function drawServer(u) {
  const page = $('page-server');
  $('upd-running').textContent = u.running && u.running !== 'dev' ? u.running : 'A development build';
  $('upd-latest').replaceChildren(u.latest ? u.latest : el('span', { class: 'sub' }, u.available ? 'Not checked yet' : 'Update checks are not set up on this server'));
  $('upd-checked').textContent = u.checkedAt ? when(u.checkedAt) : '—';
  $('upd-apps').textContent = `Mohur ${u.oldestApp} or newer can sign in`;
  $('upd-check').disabled = !u.available;
  $('upd-daily').disabled = !u.available;
  $('upd-daily').checked = Boolean(u.daily);
  $('upd-new').hidden = !u.newer;
  if (u.newer) {
    $('upd-new-title').textContent = `Mohur ${u.latest} is out. This server runs ${u.running}.`;
    $('upd-command').textContent = u.command;
    // Only the release page on GitHub is ever linked.
    $('upd-release').href = /^https:\/\/github\.com\/denyfirst\/mohur\/releases\/tag\/v\d+\.\d+\.\d+$/.test(u.release) ? u.release : 'https://github.com/denyfirst/mohur/releases';
  }
  showUpdate(u.newer ? u.latest : '');
  if (u.tampered) notice(page, u.error, 'bad');
  else if (u.older) notice(page, olderList(u), 'bad');
  else if (u.error) notice(page, u.error, 'warn');
  else notice(page, '');
}

// olderList says that GitHub names a release as its latest that is older than
// one this server knows: the list is signed all the same, so only what is
// known here tells it from the newest (S26).
function olderList(u) {
  const known = u.latest === u.running ? `this server runs ${u.running}` : `${u.latest} is out`;
  return `GitHub named ${u.older} as the latest release, but ${known}. Releases are never taken back, so someone may be keeping updates from this server.${u.newer ? ` If a later check says the same, upgrade by hand: on the server, run the install lines with V=${u.latest}, all but the last, then sudo sh install.sh --binary="mohurd_\${V}_linux_\${A}"` : ''}`;
}

const DAY = 24 * 3600 * 1000;

// drawCertificate shows how the server's certificate stands, and what to do
// when no newer one takes its place.
function drawCertificate(c) {
  $('crt').hidden = !c;
  if (!c) return;
  showCertificate(c);
  // First on the page while it needs the admin, as the banner leads here.
  $(c.attention ? 'upd-new' : 'bak').before($('crt'));
  const pill = $('crt-pill');
  pill.dataset.kind = c.attention || 'good';
  pill.textContent = !c.until ? 'None yet' : c.ended ? 'Ended' : c.attention === 'bad' ? 'Ends soon'
    : !c.attention ? (c.auto ? 'Renews itself' : 'Valid')
      : c.auto ? (c.unkept && !c.problem ? 'Not kept' : 'Not renewed') : c.problem ? 'New one not used' : 'Ends soon';
  const left = Math.floor((c.until * 1000 - Date.now()) / DAY);
  $('crt-until').replaceChildren(c.until ? shortDay(c.until) : 'None yet', ...(c.until && !c.ended ? [el('span', { class: 'sub' }, left < 1 ? ' less than a day' : left === 1 ? ' 1 day left' : ` ${left} days left`)] : []));
  $('crt-from').textContent = c.auto ? "Let's Encrypt" : 'Your own files';
  $('crt-renew').textContent = !c.auto ? 'With new files' : c.renew ? `From ${shortDay(c.renew)}, by itself` : 'By itself';
  const notes = [];
  if (c.auto && c.problem) notes.push(`${c.until ? 'Not renewed' : 'Not issued'} so far. ${c.problem} Tried ${when(c.tried)}. Mohur asks again${c.next ? ' at ' + when(c.next) : ' by itself'}, or at once after sudo systemctl restart mohurd.`);
  else if (c.auto && !c.until) notes.push("Mohur is asking Let's Encrypt for it. This takes a minute or two; if it fails, the reason stands here.");
  else if (c.auto && c.attention && !c.unkept) notes.push("Mohur asks Let's Encrypt for a new one at least once a day. If the dates here look wrong, check this server's clock with timedatectl.");
  if (c.unkept) notes.push("The new certificate is served, but the database did not take it, so a restart is without it. Check that the disk with Mohur's data has free space. Mohur tries again every hour.");
  if (!c.auto && c.problem) notes.push(`The files changed, but the new certificate is not used. ${c.problem} The one before it stays in use.`);
  else if (!c.auto && c.attention) notes.push('Put a new certificate and its key in place of the old files. Mohur uses them within a minute, without a restart.');
  $('crt-notes').replaceChildren(...notes.map((t) => el('p', { class: 'notice', ...(c.attention ? { 'data-kind': c.attention } : {}) }, t)));
  $('crt-file').hidden = !c.file;
  $('crt-file').textContent = c.file ? `Read from ${c.file}.` : '';
}

// drawBackups shows the daily copies: a copy within the last two days is
// fine, an older one is late, and a failed attempt says why.
function drawBackups(b) {
  $('bak-on').hidden = !b.available;
  $('bak-off').hidden = b.available;
  const newest = b.newest ? Date.parse(b.newest.at) : 0;
  const late = newest && Date.now() - newest > 2 * DAY;
  const pill = $('bak-pill');
  if (!b.available) { pill.textContent = 'Off'; pill.dataset.kind = 'none'; }
  else if (b.failed) { pill.textContent = 'Last copy failed'; pill.dataset.kind = 'bad'; }
  else if (!newest) { pill.textContent = 'First copy soon'; pill.dataset.kind = 'none'; }
  else if (late) { pill.textContent = 'Late'; pill.dataset.kind = 'warn'; }
  else { pill.textContent = 'Daily'; pill.dataset.kind = 'good'; }
  $('bak-failed').textContent = b.failed ? `${b.failed.reason}. Tried ${when(Date.parse(b.failed.at) / 1000)}; it tries again on its own.` : '';
  const ahead = b.ahead || 0;
  $('bak-ahead').textContent = !ahead ? '' : ahead === 1
    ? 'One copy is named after now: this server\'s clock was ahead when it was made, or is behind now. It goes once it has stayed so for a day.'
    : `${ahead} copies are named after now: this server's clock was ahead when they were made, or is behind now. They go once they have stayed so for a day.`;
  $('bak-newest').replaceChildren(newest ? when(newest / 1000) : el('span', { class: 'sub' }, 'None yet'));
  $('bak-count').textContent = `${b.count || 0} of ${b.keep}`;
  $('bak-size').replaceChildren(b.newest ? mib(b.newest.size) : '—');
  $('bak-folder').textContent = b.folder || '';
  $('bak-key').textContent = b.keyFile || '';
  $('bak-command').textContent = b.command || '';
}

function mib(n) {
  return n < 1024 * 1024 ? `${Math.max(1, Math.round(n / 1024))} KiB` : `${(n / 1024 / 1024).toFixed(1)} MiB`;
}

// ── What is kept ─────────────────────────────────────────────────────────

// keptFor says a retention choice in words: 0 is no limit.
function keptFor(days) {
  return days === 0 ? 'No limit' : days === 365 ? '1 year' : `${days} days`;
}

let retention = { days: 0, eraseOnRemoval: false };

// drawRetention shows the two choices and what is kept for a fixed time.
function drawRetention(r) {
  retention = r;
  const group = $('ret-days');
  group.replaceChildren(...r.choices.map((d) => el('label', {},
    el('input', { type: 'radio', name: 'ret-days', value: String(d), class: 'visually-hidden', onchange: () => once('retention', () => chooseDays(d)) }), el('span', {}, keptFor(d)))));
  for (const input of group.querySelectorAll('input')) input.checked = Number(input.value) === r.days;
  $('ret-days-hint').textContent = r.days === 0
    ? 'Apps keep messages until Mohur is removed from the computer.'
    : `Each app deletes messages ${r.days === 365 ? 'a year' : r.days + ' days'} after they reached it, and says so in every conversation.`;
  $('ret-erase').checked = r.eraseOnRemoval;
  $('ret-erase-hint').textContent = r.eraseOnRemoval
    ? 'Their app deletes their conversations, contacts and keys the next time it connects, and says so. It cannot do this while it stays offline.'
    : 'Their app says they were removed and stops, and their conversations stay on their computer.';
  $('ret-queue').textContent = `${r.queueDays} days on this server, encrypted, then dropped.`;
  $('ret-reports').textContent = `${r.reportDays} days after they are handled.`;
  $('ret-left').textContent = 'User name, name and day, which admin removed them, the partners they could write with, whether their app was to delete their conversations, and the number and public sign-in key of each of their devices: '
    + `for good, so that the name is never given again and each device can be told. Those who wrote with them are told for ${r.leftDays} days.`;
  $('ret-devices').textContent = `Number, public sign-in key and day, so that the device can be told: the newest ${r.removed} of each person. If another of the person's devices removed it, which one, and until the person leaves, both names.`;
  $('ret-copies').textContent = `The newest ${r.copies}, one a day. What is deleted stays in them for up to ${r.copies} days.`;
}

// saveRetention saves next over the choice the admin saw. When another holds
// by now, nothing is saved and the page shows that one, so a question about a
// shorter time is always asked against what holds (C65).
async function saveRetention(was, next, said) {
  try {
    drawRetention(await api('retention', { ...next, was: { days: was.days, eraseOnRemoval: was.eraseOnRemoval } }));
    notice($('page-server'), said, 'good');
  } catch (e) {
    drawRetention(e.stale ? await api('retention').catch(() => retention) : retention);
    notice($('page-server'), e.message, e.stale ? 'warn' : 'bad');
  }
}

// chooseDays asks before anything is deleted: a shorter time deletes older
// messages from every computer.
async function chooseDays(days) {
  const was = retention;
  const shorter = days !== 0 && (was.days === 0 || days < was.days);
  if (shorter) {
    const words = days === 365 ? 'a year' : `${days} days`;
    const yes = await confirmAction(`Keep messages for ${words}?`, `Each of your people's apps deletes messages older than ${words} the next time it connects. This cannot be undone.`, `Keep ${words}`, [
      'It counts from when a message reached the computer, and says so in every conversation.',
      'Messages still waiting to go out that are older are deleted too.',
      "Partners' people keep their own copies, as their organization chooses.",
    ]);
    if (!yes) { drawRetention(retention); return; }
  }
  await saveRetention(was, { days, eraseOnRemoval: was.eraseOnRemoval },
    days === 0 ? 'Apps now keep messages with no limit.' : `Apps now keep messages for ${days === 365 ? 'a year' : days + ' days'}.`);
}

async function server() {
  const [u, c, b, r] = await Promise.all([api('updates'), api('certificate'), api('backups'), api('retention')]);
  drawServer(u);
  drawCertificate(c);
  drawBackups(b);
  drawRetention(r);
}

async function overview() {
  const o = state.org;
  $('ov-name').textContent = o.name;
  $('ov-domain').textContent = o.domain;
  $('ov-verified').textContent = o.dnsChecked ? 'Verified' : 'Not verified yet';
  $('ov-verified').dataset.kind = o.dnsChecked ? 'good' : 'warn';
  $('ov-server').textContent = 'https://' + o.server;
  const mine = newest('overview');
  const [ppl, prt] = await Promise.all([api('people'), api('partners')]);
  if (!mine()) return;
  const active = ppl.filter((p) => p.state === 'active').length;
  const invited = ppl.length - active;
  const connected = prt.filter((p) => p.state === 'connected').length;
  const waiting = prt.filter((p) => p.state === 'incoming').length;
  $('ov-people').textContent = active;
  $('ov-people-sub').textContent = invited ? `${invited} invited, not joined yet` : 'using Mohur';
  $('ov-partners').textContent = connected;
  $('ov-partners-sub').textContent = waiting ? `${waiting} waiting for your answer` : 'connected';
  step('ov-step-domain', Boolean(o.dnsChecked), o.dnsChecked ? 'Verified' : 'Not yet');
  step('ov-step-people', active > 0, active ? `${active} joined` : invited ? 'Invited' : 'Not yet');
  step('ov-step-partners', connected > 0, connected ? `${connected} connected` : waiting ? `${waiting} waiting` : 'Not yet');
  const done = [Boolean(o.dnsChecked), active > 0, connected > 0].filter(Boolean).length;
  $('ov-steps').dataset.done = String(done);
  $('ov-progress').textContent = done === 3 ? 'All done' : `${done} of 3 done`;
}

function step(id, done, text) {
  const card = $(id);
  if (done) card.dataset.done = ''; else delete card.dataset.done;
  const p = card.querySelector('[data-pill]');
  p.textContent = text;
  p.dataset.kind = done ? 'good' : 'none';
}

// requests shows on the rail how many partners wait for the admin.
function requests(n) {
  $('rail-requests').hidden = n === 0;
  $('rail-requests').textContent = n;
}

// writesWith says, for one person, whom they can write to, and with which
// chosen partners once the connection is made.
function writesWith(p) {
  const now = p.partners || [];
  const later = (p.partnerDomains || []).map((d) => partnerChoices.find((c) => c.domain === d))
    .filter((c) => c && c.state !== 'connected').map((c) => c.name);
  const words = now.length ? 'Writes with ' + listWords(['colleagues', ...now]) : later.length ? 'Writes with colleagues' : 'Writes with colleagues only';
  return later.length ? `${words} · ${listWords(later)} once connected` : words;
}

function listWords(items) {
  if (items.length <= 1) return items.join('');
  if (items.length > 4) return items.slice(0, 3).join(', ') + ' and ' + (items.length - 3) + ' more';
  return items.slice(0, -1).join(', ') + ' and ' + items[items.length - 1];
}

// choiceWord says where a partner stands, next to its name in a picker.
const choiceWords = { outgoing: 'waiting for them', incoming: 'wants to connect', 'key-changed': 'key changed' };

// pickList fills a list of checkboxes: items are [value, label, note].
function pickList(ul, name, items, checked, empty) {
  ul.replaceChildren();
  for (const [value, label, note] of items) {
    const box = el('input', { type: 'checkbox', name, value });
    box.checked = checked.includes(value);
    ul.append(el('li', {}, el('label', {}, box, el('span', {}, label), el('span', { class: 'sub' }, note || ''))));
  }
  if (!items.length) ul.append(el('li', { class: 'none' }, empty));
}

const picked = (ul) => [...ul.querySelectorAll('input:checked')].map((b) => b.value);

// pickAgain draws a list that others changed while its dialog was open, from
// was to now: as it is now, with what the admin ticked or cleared on top.
// Nothing was saved; the dialog says what others changed, and the admin looks
// again (C58).
function pickAgain(d, ul, name, items, was, now, button) {
  const ticked = picked(ul);
  const names = Object.fromEntries([...ul.querySelectorAll('input')].map((b) => [b.value, b.nextElementSibling.textContent]));
  for (const [value, label] of items) names[value] = label;
  const own = (v) => ticked.includes(v) !== was.includes(v);
  pickList(ul, name, items, items.map(([v]) => v).filter((v) => (own(v) ? ticked : now).includes(v)), '');
  const off = was.filter((v) => !now.includes(v));
  const gone = ticked.filter((v) => !off.includes(v) && !items.some(([value]) => value === v));
  const said = (list, one, more) => (list.length ? [`${listWords(list.map((v) => names[v] || v))} ${list.length === 1 ? one : more}`] : []);
  const changes = [...said(off, 'was taken off', 'were taken off'), ...said(gone, 'is not there any more', 'are not there any more'),
    ...said(now.filter((v) => !was.includes(v)), 'was added', 'were added')];
  notice(d, `This changed on another page while you had it open${changes.length ? ': ' + changes.join(', and ') : ''}. Nothing was saved yet. Look again, then press ${button}.`, 'warn');
}
const partnerItems = (choices) => choices.map((c) => [c.domain, c.name, choiceWords[c.state] || c.domain]);

let partnerChoices = [];

// appOlder reports whether app version a (such as 0.1.0) comes before b.
function appOlder(a, b) {
  const x = a.split('.').map(Number);
  const y = b.split('.').map(Number);
  for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i] < y[i];
  return false;
}

// seenWords says the day, in UTC, a device last signed in: the server keeps
// the day, not the time.
function seenWords(seen) {
  if (!seen) return '';
  const today = Math.floor(Date.now() / 86400000) * 86400;
  if (seen === today) return 'last signed in today';
  if (seen === today - 86400) return 'last signed in yesterday';
  const d = new Date(seen * 1000);
  const year = d.getUTCFullYear() === new Date().getUTCFullYear() ? {} : { year: 'numeric' };
  return 'last signed in ' + d.toLocaleDateString(undefined, { timeZone: 'UTC', day: 'numeric', month: 'short', ...year });
}

// deviceLines lists a person's devices: which device added each and when,
// the app on it and the day it last signed in, and Remove on any but the
// last. Below them are devices that another of the person's removed lately,
// as a stolen one could do that.
function deviceLines(p, oldestApp) {
  const byId = new Map(p.devices.map((d) => [d.id, d]));
  return el('ul', { class: 'device-lines', 'aria-label': `${p.name}'s devices` }, ...p.devices.map((d) => {
    const how = !d.addedBy ? 'joined with an invite' : byId.has(d.addedBy) ? `added from ${byId.get(d.addedBy).label}` : 'added from a device since removed';
    const old = d.app && oldestApp && appOlder(d.app, oldestApp);
    const facts = el('span', { class: 'device-facts' }, `${how}, ${shortDay(d.joined)}`);
    if (d.app) facts.append(' · ', el('span', old ? { class: 'old-app', title: `Older than Mohur ${oldestApp}, the oldest this server takes` } : {}, `Mohur\u00a0${d.app}${old ? ' (out of date)' : ''}`));
    const seen = seenWords(d.seen);
    if (seen) facts.append(' · ' + seen);
    const remove = p.devices.length > 1
      ? el('button', { type: 'button', class: 'link-button', 'aria-label': `Remove ${d.label} from ${p.name}'s devices`, onclick: onRow('people', p.username, () => removeDevice(p, d)) }, 'Remove')
      : null;
    return el('li', {}, glyph('i-device'), el('span', { class: 'device-who' }, el('strong', {}, d.label), facts), remove);
  }), ...(p.removed || []).map((g) => el('li', { class: 'device-removed' }, glyph('i-device'), el('span', { class: 'device-who' }, el('strong', {}, g.label),
    el('span', { class: 'device-facts' }, `removed on ${shortDay(g.at)} from ${g.by}${g.byGone ? ', which was removed since' : `. If ${p.name} did not do that, ${g.by} may be stolen: choose New device.`}`)))));
}

// personNow reads a person on the list again, and the partners there are, so
// a dialog starts from how things are now, however long the page was open.
async function personNow(p) {
  const [list, choices] = await Promise.all([api('people'), api('partners/choices')]);
  partnerChoices = choices;
  const now = list.find((x) => x.username === p.username && x.created === p.created);
  if (!now) throw new Error(`${p.name} is not on this list any more.`);
  now.devices ||= [];
  return now;
}

async function people() {
  $('people-title').textContent = 'People in ' + state.org.name;
  const mine = newest('people');
  const [list, choices, upd, left] = await Promise.all([api('people'), api('partners/choices'), api('updates'), api('people/left')]);
  if (!mine()) return;
  partnerChoices = choices;
  const ul = $('people-list');
  ul.replaceChildren();
  $('people-empty').hidden = list.length > 0;
  for (const p of list) {
    p.devices ||= [];
    const does = (act) => onRow('people', p.username, act);
    const side = el('div', { class: 'row-side' });
    if (p.state === 'active') {
      // An app older than this server allows was last seen before an upgrade.
      if (p.devices.some((d) => d.app && appOlder(d.app, upd.oldestApp))) side.append(pill('App out of date', 'warn'));
      else side.append(pill('Joined', 'good'));
      side.append(el('button', { type: 'button', class: 'secondary small', onclick: does(() => resetDevice(p)) }, 'New device'));
    } else {
      // No invite at all: a restore stopped every invite in its copy.
      const label = !p.inviteExpires ? 'No invite' : ranOut(p) ? 'Invite expired' : 'Invited';
      side.append(pill(label, label === 'Invited' ? 'none' : 'warn'));
      side.append(el('button', { type: 'button', class: 'secondary small', onclick: does(async () => openInvite(await personNow(p))) }, 'New invite'));
    }
    side.append(el('button', { type: 'button', class: 'secondary small', onclick: does(() => removePerson(p)) }, p.known ? 'Remove' : 'Withdraw'));
    // Each device's line says when it joined.
    const sub = p.address + ' · ' + (p.state === 'active' ? `added ${shortDay(p.created)}` : !p.inviteExpires ? 'needs a new invite'
      : ranOut(p) ? `invite expired on ${when(p.inviteExpires)}` : `invite works until ${when(p.inviteExpires)}`);
    const writes = el('span', { class: 'access-line' }, writesWith(p));
    if (choices.length) writes.append(el('button', { type: 'button', class: 'link-button', onclick: does(async () => openPerson(await personNow(p))) }, 'Change partners'));
    ul.append(el('li', { class: 'row' }, el('span', { class: 'avatar', 'aria-hidden': 'true' }, initials(p.name)),
      el('div', { class: 'row-main' }, el('strong', {}, p.name), el('span', { class: 'sub' }, sub), writes), side,
      p.state === 'active' && p.devices.length ? deviceLines(p, upd.oldestApp) : null));
  }
  drawLeft(left);
}

const ranOut = (p) => p.inviteExpires * 1000 < Date.now();

// drawLeft lists the people who left, the most recent first.
function drawLeft(left) {
  $('left-section').hidden = left.length === 0;
  $('left-count').textContent = left.length === 1 ? '1 person' : `${left.length} people`;
  $('left-list').replaceChildren(...left.map((p) => {
    const told = p.partners === 0 ? 'colleagues were told' : p.partners === 1 ? 'colleagues and 1 partner were told' : `colleagues and ${p.partners} partners were told`;
    return el('li', { class: 'row', 'data-left': '' }, el('span', { class: 'avatar', 'aria-hidden': 'true' }, initials(p.name)),
      el('div', { class: 'row-main' }, el('strong', {}, p.name), el('span', { class: 'sub' }, `${p.address} · removed by ${p.by} on ${longDay(p.left)} · ${told}`)),
      el('div', { class: 'row-side' }, pill('Left', 'none')));
  }));
}

// longDay says a date in full, such as 3 December 2026.
function longDay(unix) {
  return new Date(unix * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' });
}

let personFor = null;
function openPerson(p) {
  personFor = p;
  const d = $('person-dialog');
  $('person-title').textContent = `Partners ${p.name} can write with`;
  pickList($('person-partners'), 'partners', partnerItems(partnerChoices), p.partnerDomains || [], 'No partners yet.');
  notice(d, '');
  showDialog(d);
}

// renewFor is the invited person whose invite the dialog renews, or null
// for someone new: a new invite never takes over anyone's record.
let renewFor = null;
function openInvite(person) {
  const d = $('invite-dialog');
  renewFor = person || null;
  $('invite-form').hidden = false;
  $('invite-made').hidden = true;
  $('invite-form').reset();
  notice(d, '');
  $('invite-domain').textContent = '@' + state.org.domain;
  $('invite-title').textContent = person ? 'New invite for ' + person.name : 'Invite someone to ' + state.org.name;
  // An invite works only once apps can check the domain record.
  $('invite-dns').textContent = state.org.dnsChecked ? ''
    : 'Your domain record has not checked out yet, so no one can join with an invite until it does. Check it on the Domain page.';
  // A renewal keeps the user name; someone who had a device keeps their
  // name too, as colleagues and partners know them by it.
  $('invite-user').readOnly = Boolean(person);
  $('invite-name').readOnly = Boolean(person && person.known);
  delete $('invite-user').dataset.touched;
  if (person) {
    $('invite-name').value = person.name;
    $('invite-user').value = person.username;
  }
  pickList($('invite-partners'), 'partners', partnerItems(partnerChoices), person ? person.partnerDomains || [] : [], '');
  $('invite-partners-box').hidden = partnerChoices.length === 0;
  showDialog(d);
  (person ? $('invite-form').querySelector('[type=submit]') : $('invite-name')).focus();
}

function showInvite(name, res) {
  $('invite-form').hidden = true;
  $('invite-made').hidden = false;
  $('invite-made-hint').textContent = `Send this to ${name} in any way you like. ${name.split(/\s+/)[0]} opens Mohur on their own computer and pastes it there. You do not need to approve anything. It works once, until ${when(res.expires)}.`;
  $('invite-code').textContent = res.invite;
}

// resetDevice stops all of a person's devices and shows an invite for a new
// one, both in one change on the server.
async function resetDevice(row) {
  const p = await personNow(row);
  const first = p.name.split(/\s+/)[0];
  const n = p.devices.length;
  if (!n) throw new Error(`${p.name} has no device now, so there is nothing to reset. Choose New invite to make another invite.`);
  const stop = n > 1 ? `All ${n} of ${first}'s devices stop` : `${first}'s device stops`;
  if (!await confirmAction(`New device for ${p.name}?`, `${stop} working at once, and you get a new invite for ${first}. Use this when ${first} has lost every device; a computer is added from one they still have.`, 'Reset devices', [
    `The next time ${n > 1 ? 'each of them' : 'it'} connects, it deletes ${first}'s keys and conversations on it.`,
    `The computer ${first} joins on starts without earlier messages. Those who wrote with ${first} keep theirs.`,
    `Everyone who writes with ${first} sees that their devices changed.`,
  ])) return;
  const res = await api('people/reset', { username: p.username });
  // The code is shown first, so a list that fails to load cannot hide it.
  openInvite();
  showInvite(p.name, res);
  await people().catch(() => {});
}

// removeDevice takes one device away from a person who has others.
async function removeDevice(row, line) {
  const p = await personNow(row);
  const d = p.devices.find((x) => x.id === line.id);
  if (!d) throw new Error(`${line.label} is not one of ${p.name}'s devices any more.`);
  if (p.devices.length === 1) throw new Error(`${d.label} is ${p.name}'s only device now. Remove ${p.name}, or choose New device.`);
  const first = p.name.split(/\s+/)[0];
  const rest = p.devices.length - 1;
  if (!await confirmAction(`Remove ${d.label}?`, `${first} keeps using Mohur on ${rest === 1 ? 'their other device' : `their other ${rest} devices`}.`, 'Remove device', [
    `${d.label} is signed out at once and says it was removed. The next time it connects, it deletes ${first}'s keys and conversations on it.`,
    `Messages waiting for it are deleted. ${first}'s other ${rest === 1 ? 'device keeps' : 'devices keep'} everything.`,
    'Colleagues and partners stop sending to it. They are not told.',
  ])) return;
  await api('people/devices/remove', { username: p.username, device: d.id });
  await people();
  notice($('page-people'), `${d.label} was removed from ${p.name}'s devices.`);
}

// removePerson takes someone out in one step. Someone who joined leaves for
// good, and those who wrote with them are told; an invite that was never
// used is simply withdrawn. The question says what becomes of the
// conversations by the choice that holds now, and the server removes no one
// when that changed before the answer.
async function removePerson(row) {
  const [p, kept] = await Promise.all([personNow(row), api('retention')]);
  const first = p.name.split(/\s+/)[0];
  const asked = p.known
    ? confirmAction(`Remove ${p.name}?`, `${first} leaves ${state.org.name} on Mohur. This cannot be undone.`, `Remove ${first}`, [
      kept.eraseOnRemoval
        ? `${first}'s app is signed out at once, says it was removed and stops. It deletes their conversations the next time it connects, as you chose.`
        : `${first}'s app is signed out at once, says it was removed and stops. Their conversations stay on their computer.`,
      `Messages and files waiting for ${first} are deleted.`,
      `Colleagues${p.partners.length ? ' and people at ' + listWords(p.partners) : ''} who wrote with ${first} see that ${first} left. Their conversations stay, closed.`,
      `The user name ${p.username} is never given to anyone else, so no one is taken for ${first}.`,
    ])
    : confirmAction(`Withdraw ${p.name}'s invite?`, `The invite stops working. ${first} never joined, so nothing else changes, and the user name ${p.username} is free again.`, 'Withdraw invite');
  if (!await asked) return;
  // A withdrawal says so: someone who joined meanwhile is then not removed,
  // and the page says why.
  const res = await api('people/remove', { username: p.username, withdraw: !p.known, erase: kept.eraseOnRemoval });
  await people();
  notice($('page-people'), res.left ? `${p.name} was removed. Everyone who wrote with ${first} sees that ${first} left.` : `${p.name}'s invite was withdrawn.`);
}

// ── Reports ──────────────────────────────────────────────────────────────

function openReports(n) {
  $('rail-reports').hidden = n === 0;
  $('rail-reports').textContent = n;
}

// manyFrom is how many open reports of one person are offered to be handled
// at once.
const manyFrom = 3;

async function reports() {
  const mine = newest('reports');
  const { reports: list, damaged, mostOpen } = await api('reports');
  if (!mine()) return;
  const open = list.filter((r) => !r.closed);
  openReports(open.length);
  drawMany(open, mostOpen);
  $('report-empty').hidden = list.length > 0 || damaged > 0;
  $('report-damaged').hidden = damaged === 0;
  $('report-damaged').textContent = `${damaged === 1 ? 'One report' : damaged + ' reports'} could not be read, as the server's database is damaged there. A daily copy may still have ${damaged === 1 ? 'it' : 'them'}: see Backups on the Server page.`;
  $('report-list').replaceChildren(...list.map((r) => {
    const about = r.aboutName ? `${r.aboutName} (${r.about})` : r.about;
    const { where, next, page } = standing(r);
    const main = el('div', { class: 'row-main' },
      el('strong', {}, `${r.fromName} reported ${about}`),
      el('span', { class: 'sub' }, `${r.reasonText} · ${where} · ${when(r.at)}`));
    if (r.note) main.append(el('blockquote', { class: 'report-note' }, r.note));
    if (r.noteLost) main.append(el('span', { class: 'access-line' }, `${r.fromName} wrote a note, but it can no longer be read.`));
    if (next) main.append(el('span', { class: 'access-line' }, next));
    if (r.fromLeft) main.append(el('span', { class: 'access-line' }, `${r.fromName} left on ${shortDay(r.fromLeft)}.`));
    const side = el('div', { class: 'row-side' });
    if (r.closed) {
      side.append(pill('Handled', 'good'));
      main.append(el('span', { class: 'sub' }, `Handled by ${r.closedBy} on ${when(r.closed)}`));
    } else {
      side.append(pill('Open', 'warn'));
      if (page) side.append(el('a', { class: 'button secondary small', href: '/' + page.toLowerCase(), 'data-link': '' }, page));
      side.append(el('button', { type: 'button', class: 'small', onclick: onRow('reports', r.id, () => closeReports([r])) }, 'Mark handled'));
    }
    const li = el('li', { class: 'row' }, el('span', { class: 'avatar flag', 'aria-hidden': 'true' }), main, side);
    if (r.closed) li.dataset.closed = ''; else li.dataset.attention = '';
    return li;
  }));
}

// standing says how the person a report is about stands now, what the admin can
// do about them, and on which page; nothing where nothing is left to do (C80).
function standing(r) {
  const org = r.aboutOrg || r.about.split('@')[1];
  if (r.stands === 'left') return { where: `left ${r.aboutHere ? '' : org + ' '}on ${shortDay(r.aboutLeft)}`, next: `${r.aboutName} can no longer write to anyone.` };
  if (r.stands === 'ended') return { where: 'at ' + org, next: `You are not connected with ${org} now, so no one there can write to your people.` };
  if (r.aboutHere) {
    if (r.stands === 'none') return { where: 'no one here has this address' };
    return { where: 'one of your people', next: 'You can remove this person on the People page.', page: 'People' };
  }
  return { where: r.stands === 'none' ? `at ${org}, not on its list of people now` : 'at ' + org,
    next: `You can stop your people writing with ${org}, or disconnect it, on the Partners page.`, page: 'Partners' };
}

// drawMany lists those who have several open reports, to be marked handled in
// one press (S16).
function drawMany(open, most) {
  const by = new Map();
  for (const r of open) by.set(r.from, [...(by.get(r.from) || []), r]);
  const many = [...by.values()].filter((l) => l.length >= manyFrom).sort((a, b) => b.length - a.length);
  $('report-many').hidden = many.length === 0;
  $('report-many').replaceChildren(...many.map((l) => {
    const { from, fromName: name, fromLeft } = l[0];
    const sub = fromLeft ? `${name} left on ${shortDay(fromLeft)}.` : l.length >= most ? `That is the most one person can have. ${name} can send more once you have handled some.`
      : 'You can mark them handled one by one below, or all at once.';
    return el('li', { class: 'row' }, el('span', { class: 'avatar', 'aria-hidden': 'true' }, initials(name)),
      el('div', { class: 'row-main' }, el('strong', {}, `${name} sent ${l.length === open.length ? `all ${l.length}` : `${l.length} of the ${open.length}`} open reports`), el('span', { class: 'sub' }, sub)),
      el('div', { class: 'row-side' }, el('button', { type: 'button', class: 'secondary small', onclick: onRow('reports', 'all of ' + from, async () => {
        if (await confirmAction(`Mark ${l.length} reports handled?`, `These are the open reports from ${name} on this page. They stay here, as handled.`, 'Mark handled', [], 'calm')) await closeReports(l);
      }) }, `Mark all ${l.length} handled`)));
  }));
}

// closeReports marks the reports it is given handled: only what the page
// showed, so one that came since stays open.
async function closeReports(list) {
  const { handled } = await api('reports/close', { ids: list.map((r) => r.id) });
  await reports();
  notice($('page-reports'), list.length === 1 ? 'Marked handled.' : `${handled === 1 ? 'One report' : handled + ' reports'} from ${list[0].fromName} marked handled.`);
}

const stateWords = {
  connected: ['Connected', 'good'],
  outgoing: ['Waiting for them', 'none'],
  incoming: ['Wants to connect', 'warn'],
  'key-changed': ['Key changed', 'bad'],
};

// theirsWords says how many of a partner's people ours see. A list from
// before the partner stopped answering is said to be that (C59).
function theirsWords(p) {
  if (p.state !== 'connected') return '';
  if (p.theirs === undefined) return ' · its list of people is not read yet';
  if (p.theirsOld) return ` · you saw ${p.theirs || 'none'} of their people when it last answered`;
  if (p.theirs === 0) return ' · you see none of their people yet';
  return ` · you see ${p.theirs} of their people`;
}

// sinceWords says since when a partner stands as it does. One connected before
// that was kept says when it was asked (C122).
function sinceWords(p) {
  if (p.state === 'key-changed') return 'paused until you review its new key';
  if (p.state === 'connected' && p.since) return `connected since ${shortDay(p.since)}`;
  return `asked ${shortDay(p.since || p.created)}`;
}

// versionLine says that a partner runs another Mohur than this one, as its
// last certain answer or request showed, what that means here and who must
// update. An older partner's admin is not told on their own pages, so the
// words to send them come with it.
function versionLine(p, i) {
  if (p.version === 'newer') {
    const what = p.state === 'outgoing'
      ? ' Update Mohur on this server to the latest release; your request goes once it has.'
      : ' Update Mohur on this server to the latest release. Messages wait meanwhile, at most 30 days.';
    return [el('span', { class: 'must-update' }, glyph('i-up'),
      el('span', {}, el('strong', {}, `${p.name} runs a newer version of Mohur that no longer takes this server's requests.`), what))];
  }
  if (p.version !== 'older') return [];
  const what = {
    outgoing: ' Your request goes once its admin updates Mohur to the latest release.',
    incoming: ' You can accept now. Messages between your people and theirs wait until its admin updates Mohur to the latest release, at most 30 days.',
  }[p.state] || ' Ask its admin to update Mohur to the latest release. Until then messages between your people and theirs wait, at most 30 days, and on Mohur 0.1.5 or older, conversations its people already have with yours stop working after about a week.';
  const line = el('span', { class: 'must-update' }, glyph('i-wait'),
    el('span', {}, el('strong', {}, `${p.name} runs an older version of Mohur.`), what));
  if (!p.updateWords) return [line];
  const id = `update-words-${i}`;
  return [line, el('div', { class: 'pass-on' }, el('span', { class: 'help' }, 'Its own pages do not say so. Send its admin these words:'),
    el('div', { class: 'copy-field' }, el('output', { id }, p.updateWords), copyButton(id)))];
}

// clockLine says how far a partner's clock is from this server's, as its last
// answer showed, and which one is likely wrong, against this computer's
// clock. Times are Unix seconds, so time zones never count; only a clock that
// is wrong does.
function clockLine(p) {
  if (!p.clock) return null;
  const span = (s) => { const m = Math.max(1, Math.round(Math.abs(s) / 60)); return m === 1 ? 'a minute' : `${m} minutes`; };
  const refused = Math.abs(p.clock) > 300;
  // This server's clock against this computer's, and the partner's.
  const here = p.now - Date.now() / 1000;
  const there = here + p.clock;
  const which = Math.abs(here) < 60
    ? ` This server's clock agrees with this computer's, so ${p.name}'s is likely wrong: ask its admin to turn on time synchronisation.`
    : Math.abs(there) < 60
      ? ` ${p.name}'s clock agrees with this computer's, so this server's is likely ${span(here)} ${here > 0 ? 'fast' : 'slow'}: turn on time synchronisation here.`
      : ' Check that time synchronisation runs on both servers.';
  const head = refused
    ? `The clocks of this server and ${p.name} differ by ${span(p.clock)}, so the two refuse each other's requests.`
    : `${p.name}'s clock is ${span(p.clock)} ${p.clock > 0 ? 'ahead of' : 'behind'} this server's.`;
  const what = refused ? ' Messages wait, at most 30 days.' : ' At more than five minutes the two servers refuse each other\'s requests.';
  return el('span', { class: 'must-update' }, glyph('i-wait'), el('span', {}, el('strong', {}, head), what + which));
}

// heldLine says since when mail waits here for a partner and when the first
// of it is deleted, once it has waited longer than a few tries, and whether
// only files wait.
function heldLine(p) {
  if (!p.heldSince || Date.now() / 1000 - p.heldSince < 10 * 60) return null;
  const why = p.heldFiles ? ' Its server has no room for them now, or the line is slow. What was written after a file in the same conversation waits with it; other messages go.' : '';
  return el('span', { class: 'must-update', 'data-kind': 'quiet' }, glyph('i-wait'),
    el('span', {}, el('strong', {}, `${p.heldFiles ? 'Files' : 'Messages'} for ${p.name} wait here since ${when(p.heldSince)}.`), why,
      ` Any it has not taken within 30 days are deleted, the first on ${shortDay(p.heldSince + 30 * 86400)}.`));
}

// requestLine says what our own request to connect waits for when it is not
// only the partner's answer: the partner dropped it unanswered, or it cannot
// check this server from a request.
function requestLine(p) {
  const words = p.unanswered
    ? ['Not answered in 30 days, so the request no longer counts.', ' Ask again to send it once more, or cancel it.']
    : p.addUs ? [`${p.name}'s admin has to add ${state.org.domain} too.`, ' Its server cannot check a request from this one, which is not at a public address on port 443. Ask its admin to press Connect on its Partners page. You are connected then.'] : null;
  return words && el('span', { class: 'must-update' }, glyph('i-wait'), el('span', {}, el('strong', {}, words[0]), words[1]));
}

function accessWords(p, names) {
  if (!p.people.length) return 'No one yet';
  return listWords(p.people.map((u) => names[u] || u));
}

async function partners() {
  const mine = newest('partners');
  const [list, ppl] = await Promise.all([api('partners'), api('people')]);
  if (!mine()) return;
  const names = Object.fromEntries(ppl.map((x) => [x.username, x.name]));
  requests(list.filter((p) => p.state === 'incoming' || p.state === 'key-changed').length);
  const ul = $('partner-list');
  ul.replaceChildren();
  $('partner-empty').hidden = list.length > 0;
  // What needs the admin comes first: a partner that must update Mohur
  // right after a changed key.
  const order = { incoming: 0, 'key-changed': 1, connected: 3, outgoing: 4 };
  // Mail waiting a day or more needs the admin too, whatever the cause.
  const longHeld = (p) => p.heldSince > 0 && Date.now() / 1000 - p.heldSince >= 86400;
  const rank = (p) => (p.unanswered || p.addUs || p.state === 'connected' && (p.version || p.clock || longHeld(p)) ? 2 : order[p.state]);
  list.sort((a, b) => rank(a) - rank(b) || a.domain.localeCompare(b.domain));
  for (const [i, p] of list.entries()) {
    const does = (act) => onRow('partners', p.domain, act);
    const version = versionLine(p, i);
    const clock = clockLine(p);
    const words = Math.abs(p.clock || 0) > 300 ? ['Clock differs', 'warn'] : { older: ['Must update', 'warn'], newer: ['Update this server', 'warn'] }[p.version];
    const [word, kind] = words && p.state === 'connected' ? words
      : p.unanswered ? ['No answer', 'warn'] : p.addUs ? ['Must add you', 'warn'] : stateWords[p.state] || [p.state, 'none'];
    const side = el('div', { class: 'row-side' }, pill(word, kind));
    const li = el('li', { class: 'row' });
    if (version.length || clock || longHeld(p) || p.unanswered || p.addUs) li.dataset.attention = '';
    if (p.unanswered) side.append(el('button', { type: 'button', class: 'small', onclick: does(() => askAgain(p)) }, 'Ask again'));
    if (p.state === 'incoming') {
      li.dataset.attention = '';
      side.append(el('button', { type: 'button', class: 'small', onclick: does(() => accept(p)) }, 'Accept'));
      side.append(el('button', { type: 'button', class: 'secondary small', onclick: does(() => removePartner(p, 'Decline')) }, 'Decline'));
    } else if (p.state === 'key-changed') {
      li.dataset.attention = '';
      side.append(el('button', { type: 'button', class: 'small', onclick: does(() => trust(p)) }, 'Review'));
      side.append(el('button', { type: 'button', class: 'secondary small', onclick: does(() => removePartner(p, 'Remove')) }, 'Remove'));
    } else {
      side.append(el('button', { type: 'button', class: 'secondary small', onclick: does(() => removePartner(p, p.state === 'outgoing' ? 'Cancel request' : 'Disconnect')) }, p.state === 'outgoing' ? 'Cancel' : 'Disconnect'));
    }
    const sub = p.state === 'incoming' ? `${p.domain} · verified by its domain · ${sinceWords(p)}`
      : `${p.domain}${theirsWords(p)} · ${sinceWords(p)}${p.unsent ? ' · not reached yet, Mohur keeps trying' : ''}`;
    const access = p.state === 'incoming' ? null : el('span', { class: 'access-line', 'data-kind': p.people.length ? 'some' : 'none' }, 'Who can write:', el('strong', {}, accessWords(p, names)),
      el('button', { type: 'button', class: 'link-button', onclick: does(() => openAccess(p)) }, p.people.length ? 'Change' : 'Choose people'));
    const details = p.securityCode ? el('details', {}, el('summary', {}, 'Security code'),
      el('p', { class: 'help' }, 'Both admins see the same code. You do not need to compare it, but you can, on a call, for extra certainty.'),
      el('p', { class: 'code-groups' }, p.securityCode)) : null;
    li.append(el('span', { class: 'avatar org', 'aria-hidden': 'true' }, initials(p.name).slice(0, 1)),
      el('div', { class: 'row-main' }, el('strong', {}, p.name), el('span', { class: 'sub' }, sub), ...version, requestLine(p), clock, heldLine(p), access), side);
    if (details) li.append(details);
    ul.append(li);
  }
}

async function askAgain(p) {
  const res = await api('partners/connect', { domain: p.domain });
  await partners();
  notice($('page-partners'), res.note || (res.state === 'connected' ? `Connected with ${p.name}.` : `${p.name} is asked again. You are connected once its admin accepts.`));
}

async function accept(p) {
  const res = await api('partners/accept', { domain: p.domain });
  notice($('page-partners'), res.note ? `Connected with ${p.name} here. ${res.note}` : `Connected with ${p.name}.`);
  await partners();
  await openAccess(p, true);
}

async function trust(p) {
  const ok = await confirmAction(`Accept the new key of ${p.newName || p.name}?`,
    `${p.domain} now shows a different organization key. Its domain record and certificate both confirm the new one. Accept it only if ${p.name} told you they moved or rebuilt their Mohur server. Accepting asks them to connect again. New security code: ${p.newCode}`, 'Accept new key');
  if (!ok) return;
  const name = p.newName || p.name;
  // A key that changed again shows on the list, to review.
  const res = await api('partners/trust', { domain: p.domain, key: p.newKey });
  await partners();
  notice($('page-partners'), res.note || (res.state === 'connected'
    ? `New key accepted. Connected with ${name} again.`
    : `New key accepted. ${name} is asked to connect again; you are connected once its admin accepts.`));
}

// endWords is the question before a partner is declined, cancelled, removed or
// disconnected: what that does, and what goes with it (C123).
function endWords(p) {
  const goes = [
    `Messages and files that still wait here for ${p.name} are deleted.`,
    `Who here can write with ${p.name} is forgotten. If you connect again, you choose them again.`,
    "Conversations stay on everyone's computers.",
  ];
  return {
    incoming: [`${p.owner || p.domain} cannot ask to connect again for 30 days. You can still connect to ${p.name} yourself.`, []],
    outgoing: [`Your request to ${p.name} is taken back. You can ask again later.`, goes.slice(0, 2)],
    'key-changed': [`The connection with ${p.name} ends, and its new key is not accepted. Connecting again later takes both admins.`, goes],
  }[p.state] || [`People at ${state.org.name} and ${p.name} can no longer write to each other. Connecting again later takes both admins.`, goes];
}

async function removePartner(p, verb) {
  const [text, goes] = endWords(p);
  if (!await confirmAction(`${verb}: ${p.name}?`, text, verb, goes)) return;
  // The server ends only what the page showed: a request another admin
  // accepted meanwhile is a connection, and stays one.
  const res = await api('partners/remove', { domain: p.domain, state: p.state });
  if (res.note) notice($('page-partners'), res.note);
  await partners();
}

// accessFor is the partner whose dialog is open, with the people chosen for
// it when the page last read them.
let accessFor = null;
const readAccess = (domain) => Promise.all([api('partners/access?domain=' + encodeURIComponent(domain)), api('people')]);
const accessItems = (ppl) => ppl.map((x) => [x.username, x.name, x.address]);

// openAccess asks who here can write with a partner, starting from who can
// now: an invite may have chosen some before the connection was made (C5).
// Right after that, it says so when no one can yet, and Later leaves it so.
async function openAccess(p, fresh) {
  const [now, ppl] = await readAccess(p.domain);
  accessFor = now;
  const d = $('access-dialog');
  $('access-title').textContent = `Who at ${state.org.name} can write with ${now.name}?`;
  $('access-hint').textContent = (fresh && !now.people.length ? 'No one can yet. ' : '') +
    `Only the people you tick see ${now.name}'s people and can write to them; ${now.name} sees only them. People you invite later are added only when you tick them.`;
  pickList($('access-people'), 'people', accessItems(ppl), now.people, 'No one here yet. Invite people on the People page.');
  $('access-all').hidden = ppl.length < 2;
  $('access-cancel').textContent = fresh ? 'Later' : 'Cancel';
  notice(d, '');
  showDialog(d);
}

let found = null;
function openConnect() {
  found = null;
  $('connect-form').reset();
  $('connect-found').hidden = true;
  $('connect-submit').textContent = 'Check';
  notice($('connect-dialog'), '');
  showDialog($('connect-dialog'));
  $('connect-domain').focus();
}

function domain() {
  const o = state.org;
  $('dom-title').textContent = o.domain;
  $('dom-name').textContent = o.recordName;
  $('dom-value').textContent = o.record;
  // The short name for each zone the domain can be managed in, the
  // registrable domain first.
  const shorts = o.recordShort || [];
  $('dom-short').replaceChildren(...shorts.map((s, i) => {
    const out = el('output', { id: `dom-short-${i}` }, s.name);
    return el('li', {}, el('span', {}, shorts.length > 1 ? `Where the provider manages ${s.zone}:` : 'That is:'),
      el('div', { class: 'copy-field' }, out, copyButton(out.id)));
  }));
  const ok = Boolean(o.dnsChecked);
  $('dom-state').dataset.kind = ok ? 'good' : 'warn';
  $('dom-pill').textContent = ok ? 'Verified' : 'Not verified yet';
  $('dom-status').textContent = ok ? `Partners can find you. Last checked ${when(o.dnsChecked)}.` : 'Add the record below, then press Check.';
  $('dom-check').className = ok ? 'secondary' : '';
}

// confirmAction asks before a change, saying what it does; items, when
// given, list what follows from it. The button is red unless the change is
// calm: one that takes nothing away. A question that comes while another is open
// is answered no, so the one on the page stays what the admin reads, and its
// answer goes to nothing else (F27).
let questionOpen = false;
function confirmAction(title, text, yes, items = [], kind = 'danger') {
  if (questionOpen) return Promise.resolve(false);
  questionOpen = true;
  const d = $('confirm-dialog');
  $('confirm-title').textContent = title;
  $('confirm-text').textContent = text;
  $('confirm-list').replaceChildren(...items.map((t) => el('li', {}, t)));
  $('confirm-list').hidden = items.length === 0;
  $('confirm-yes').textContent = yes;
  $('confirm-yes').className = kind;
  return new Promise((resolve) => {
    d.onclose = () => {
      questionOpen = false;
      resolve(d.returnValue === 'yes');
    };
    d.returnValue = '';
    $('confirm-yes').value = 'yes';
    showDialog(d);
  });
}

// ── Wiring ───────────────────────────────────────────────────────────────

function wire() {
  // The second click of a double click does nothing: by then the page may
  // show another button at the same place, such as Done over an invite that no
  // one has copied yet (C116).
  document.addEventListener('click', (ev) => {
    if (ev.detail < 2 || !ev.target.closest('button')) return;
    ev.preventDefault();
    ev.stopImmediatePropagation();
  }, true);
  // A form whose dialog closed waits for no answer.
  for (const f of document.querySelectorAll('dialog form')) {
    const d = f.closest('dialog');
    d.addEventListener('close', () => { if (!d.open) letGo(f); });
  }
  document.addEventListener('click', (ev) => {
    const a = ev.target.closest('a[data-link]');
    if (a && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey) {
      ev.preventDefault();
      if (location.pathname !== a.getAttribute('href')) history.pushState(null, '', a.getAttribute('href'));
      refresh();
      route();
      return;
    }
    const copy = ev.target.closest('[data-copy]');
    if (copy) {
      navigator.clipboard.writeText($(copy.dataset.copy).textContent).then(() => {
        // The words change in the button's span and the icon to a tick; a
        // button of plain text changes its text.
        const words = copy.querySelector('span') || copy;
        const icon = copy.querySelector('use');
        if (copy.dataset.copied === undefined) copy.dataset.was = words.textContent;
        clearTimeout(copy.copyTimer);
        copy.dataset.copied = '';
        words.textContent = 'Copied';
        if (icon) icon.setAttribute('href', '#i-check');
        copy.copyTimer = setTimeout(() => {
          words.textContent = copy.dataset.was;
          if (icon) icon.setAttribute('href', '#i-copy');
          delete copy.dataset.copied;
        }, 1500);
      });
      return;
    }
    if (ev.target.closest('[data-close]')) ev.target.closest('dialog').close();
  });
  window.addEventListener('popstate', () => {
    if (!state.admin) { load(); return; }
    refresh();
    route();
  });
  setInterval(refresh, 60000);
  document.addEventListener('visibilitychange', refresh);

  document.querySelector('.menu-toggle').addEventListener('click', () => openMenu(!document.querySelector('.rail').hasAttribute('data-open')));

  onForm('setup-code-form', async () => {
    try {
      setupCode = $('setup-code-input').value.trim();
      const res = await api('setup/start', { code: setupCode });
      showKey('setup', res);
      $('setup-code').hidden = true;
      $('setup-details').hidden = false;
      notice($('setup'), '');
      $('setup-org').focus();
    } catch (e) { notice($('setup'), e.message, 'bad'); }
  });
  $('setup-domain').addEventListener('input', () => {
    const typed = $('setup-domain').value.trim().toLowerCase();
    // The name this page was opened at is the server's, when it is under the
    // domain: its certificate is for that name. The two are compared as DNS
    // has them, as the page's own name is (C163).
    let d = typed;
    try { d = typed ? new URL('https://' + typed).hostname : ''; } catch { d = typed; }
    const here = location.hostname;
    const server = d && (here === d || here.endsWith('.' + d)) ? location.host : 'mohur.' + typed;
    if (!$('setup-server').dataset.touched) $('setup-server').value = typed ? server : '';
  });
  $('setup-server').addEventListener('input', () => { $('setup-server').dataset.touched = '1'; });
  onForm('setup-form', async () => {
    const f = Object.fromEntries(new FormData($('setup-form')));
    try {
      const res = await api('setup/finish', { ...f, code: setupCode });
      $('setup-details').hidden = true;
      $('setup-recovery').hidden = false;
      showCodes($('recovery-list'), res.recovery);
      notice($('setup'), '');
    } catch (e) {
      if (e.again) backToCode('setup');
      notice($('setup'), e.message, 'bad');
    }
  });
  $('recovery-done').addEventListener('click', () => { forgetSecrets(); history.replaceState(null, '', '/domain'); load(); });

  for (const field of document.querySelectorAll('.code-boxes > input')) {
    field.addEventListener('input', (ev) => {
      const holder = field.closest('[data-code]');
      if (holder && holder.dataset.code === 'recovery') return;
      if (holder && /[A-Za-z]/.test(field.value)) {
        const typed = field.value.trim();
        codeMode(holder, 'recovery');
        field.value = typed;
        return;
      }
      const digits = field.value.replace(/\D/g, '').slice(0, 6);
      if (field.value !== digits) field.value = digits;
      field.parentElement.dataset.filled = String(digits.length);
      if (holder && digits.length === 6 && !(ev.inputType || '').startsWith('delete')) field.form.requestSubmit();
    });
  }
  for (const b of document.querySelectorAll('.code-switch')) {
    b.addEventListener('click', () => {
      const holder = b.closest('[data-code]');
      codeMode(holder, holder.dataset.code === 'recovery' ? 'phone' : 'recovery');
      holder.querySelector('.code-boxes > input').focus();
    });
  }

  // Sign in: the name and password, then the code on a step of its own. The
  // three go to the server together, once: nothing tells the page whether
  // the password alone was right.
  const signin = $('signin-form');
  const signinStep = (n) => {
    signin.dataset.step = String(n);
    $('signin-step-1').hidden = n !== 1;
    $('signin-step-2').hidden = n !== 2;
    $('signin-code').disabled = n !== 2;
    codeMode(signin, 'phone');
  };
  onForm('signin-form', async () => {
    if (signin.dataset.step !== '2') {
      notice($('signin'), '');
      $('signin-who').textContent = $('signin-user').value.trim();
      signinStep(2);
      $('signin-code').focus();
      return;
    }
    try {
      await api('signin', { username: $('signin-user').value, password: $('signin-password').value, code: $('signin-code').value.trim() });
      signin.reset();
      signinStep(1);
      notice($('signin'), '');
      history.replaceState(null, '', wanted);
      await load();
    } catch (e) {
      notice($('signin'), e.message, 'bad');
      clearCode($('signin-code'));
      $('signin-code').focus();
    }
  });
  $('signin-back').addEventListener('click', () => {
    $('signin-password').value = '';
    notice($('signin'), '');
    signinStep(1);
    $('signin-password').focus();
  });
  for (const [id, path] of [['reset-open', '/reset'], ['reset-back', '/signin']]) {
    $(id).addEventListener('click', (ev) => {
      ev.preventDefault();
      notice($('signin'), '');
      notice($('reset'), '');
      history.pushState(null, '', path);
      load();
    });
  }
  onForm('reset-code-form', async () => {
    try {
      resetCode = $('reset-code-input').value.trim();
      const res = await api('reset/start', { code: resetCode });
      $('reset-user').value = res.admin;
      showKey('reset', res);
      $('reset-code').hidden = true;
      $('reset-details').hidden = false;
      notice($('reset'), '');
      $('reset-password').focus();
    } catch (e) { notice($('reset'), e.message, 'bad'); }
  });
  onForm('reset-form', async () => {
    const f = Object.fromEntries(new FormData($('reset-form')));
    try {
      const res = await api('reset/finish', { ...f, code: resetCode });
      $('reset-details').hidden = true;
      $('reset-recovery').hidden = false;
      showCodes($('reset-recovery-list'), res.recovery);
      notice($('reset'), '');
    } catch (e) {
      if (e.again) backToCode('reset');
      notice($('reset'), e.message, 'bad');
      clearCode($('reset-totp'));
    }
  });
  $('reset-done').addEventListener('click', () => {
    forgetSecrets();
    history.replaceState(null, '', '/');
    load();
  });
  for (const b of document.querySelectorAll('.look-button')) {
    b.addEventListener('click', async () => {
      const before = root.dataset.theme || '';
      const next = b.dataset.look;
      if (next === before) return;
      setLook(next);
      try {
        await api('look', { look: next });
      } catch (e) {
        setLook(before);
        notice(document.querySelector('.page:not([hidden])'), 'The colour scheme was not saved: ' + e.message, 'bad');
      }
    });
  }
  showLook();
  fillCipher();
  $('signout').addEventListener('click', async () => {
    await api('signout', {}).catch(() => {});
    for (const d of document.querySelectorAll('dialog[open]')) d.close();
    forgetSecrets();
    signin.reset();
    signinStep(1);
    // Whoever signs in next starts at the overview, with nothing said before.
    history.replaceState(null, '', '/');
    await load();
    notice($('signin'), '');
  });

  // Account: each change goes to the server as it is; fresh() asks for the
  // password and a code first when the server wants them. What a dialog
  // showed or had typed in it goes when it closes.
  onForm('proof-form', async (mine) => {
    const d = $('proof-dialog');
    try {
      await api('account/confirm', { password: $('proof-password').value, code: $('proof-code').value.trim() });
      if (mine()) d.close('yes');
    } catch (e) {
      if (!mine()) return; // it was cancelled, or the session ended and the sign-in page says why
      notice(d, e.message, 'bad');
      clearCode($('proof-code'));
      // After a wrong password, the next six digits would send it again.
      const field = e.message.startsWith('That password') ? $('proof-password') : $('proof-code');
      if (field.type === 'password') field.value = '';
      field.focus();
    }
  });
  $('password-dialog').addEventListener('close', () => $('password-form').reset());
  $('app-dialog').addEventListener('close', forgetAccountKey);
  $('codes-dialog').addEventListener('close', () => { $('codes-list').textContent = ''; });

  $('acct-password-open').addEventListener('click', () => {
    notice($('password-dialog'), '');
    showDialog($('password-dialog'));
    $('password-new').focus();
  });
  onForm('password-form', async () => {
    const d = $('password-dialog');
    if ($('password-new').value !== $('password-again').value) {
      notice(d, 'The two passwords differ. Type the new one again.', 'bad');
      $('password-again').value = '';
      $('password-again').focus();
      return;
    }
    try {
      const res = await fresh('account/password', { password: $('password-new').value });
      if (!res) return;
      d.close();
      await showNewCodes(null, 'Your password is changed.', res.ended);
    } catch (e) { notice(d, e.message, 'bad'); }
  });

  onButton('acct-app-open', () => newAuthenticator());
  onForm('app-form', async () => {
    const d = $('app-dialog');
    try {
      const res = await fresh('account/authenticator/finish', { totp: $('app-totp').value.trim() });
      if (!res) return;
      d.close();
      await showNewCodes(res.recovery, 'Your new authenticator works. Delete the entry before it from your app.', res.ended);
    } catch (e) {
      if (e.again) {
        await newAuthenticator(e.message);
        return;
      }
      notice(d, e.message, 'bad');
      clearCode($('app-totp'));
      $('app-totp').focus();
    }
  });

  onButton('acct-codes-open', async () => {
    notice($('page-account'), '');
    if (!(await confirmAction('Make new recovery codes?', 'The codes you have now stop working, used or not, and every other computer signed in as you is signed out.', 'Make new codes'))) return;
    try {
      const res = await fresh('account/recovery', {});
      if (res) await showNewCodes(res.recovery, 'You have ten new recovery codes.', res.ended);
    } catch (e) { notice($('page-account'), e.message, 'bad'); }
  });

  $('invite-open').addEventListener('click', () => openInvite());
  $('invite-name').addEventListener('input', () => {
    const u = $('invite-user');
    if (u.dataset.touched || u.readOnly) return;
    const first = $('invite-name').value.trim().split(/\s+/)[0] || '';
    u.value = first.normalize('NFKD').toLowerCase().replace(/ə/g, 'e').replace(/ı/g, 'i').replace(/[^a-z0-9]/g, '');
  });
  $('invite-user').addEventListener('input', () => { $('invite-user').dataset.touched = '1'; });
  // lookAgain follows a save that others' changes made stale: again shows how
  // things are now. When that cannot be read, or there is nothing to show any
  // more, the dialog closes and the page says why.
  const lookAgain = async (d, page, again) => {
    await tryOn(page, async () => {
      try { await again(); } catch (e) { d.close(); throw e; }
    });
  };
  // failed says why a form's change was not made: in its dialog, or, when that
  // closed before the answer, on its page.
  const failed = async (mine, d, page, e) => {
    if (mine()) notice(d, e.message, 'bad'); else await tryOn(page, async () => { throw e; });
  };
  onForm('invite-form', async (mine) => {
    notice($('invite-dialog'), '');
    const f = { name: $('invite-name').value, username: $('invite-user').value, partners: picked($('invite-partners')) };
    if (renewFor) Object.assign(f, { renew: renewFor.created, was: renewFor.partnerDomains });
    try {
      const res = await api('people/invite', f);
      const seen = mine();
      if (seen) {
        showInvite(f.name, res);
        delete $('invite-user').dataset.touched;
      }
      await people().catch(() => {});
      if (!seen) notice($('page-people'), `The invite for ${f.name} was made, but its window was closed before it could be shown. Choose New invite on their row to get one to send.`, 'warn');
    } catch (e) {
      if (!e.stale || !mine()) { await failed(mine, $('invite-dialog'), 'people', e); return; }
      await lookAgain($('invite-dialog'), 'people', async () => {
        const was = renewFor ? renewFor.partnerDomains : [];
        if (renewFor) renewFor = await personNow(renewFor);
        else partnerChoices = await api('partners/choices');
        pickAgain($('invite-dialog'), $('invite-partners'), 'partners', partnerItems(partnerChoices), was, renewFor ? renewFor.partnerDomains : [], 'Make invite');
      });
    }
  });

  $('access-all').addEventListener('click', () => {
    for (const b of $('access-people').querySelectorAll('input')) b.checked = true;
  });
  onForm('access-form', async (mine) => {
    notice($('access-dialog'), '');
    const people = picked($('access-people'));
    const p = accessFor;
    try {
      await api('partners/access', { domain: p.domain, was: p.people, people });
      if (mine()) $('access-dialog').close();
      notice($('page-partners'), people.length ? `Saved. ${people.length === 1 ? 'One person' : people.length + ' people'} here can write with ${p.name}.`
        : `Saved. No one at ${state.org.name} can write with ${p.name}.`);
      await partners();
    } catch (e) {
      if (!e.stale || !mine()) { await failed(mine, $('access-dialog'), 'partners', e); return; }
      await lookAgain($('access-dialog'), 'partners', async () => {
        const was = accessFor.people;
        const [now, ppl] = await readAccess(accessFor.domain);
        accessFor = now;
        pickAgain($('access-dialog'), $('access-people'), 'people', accessItems(ppl), was, now.people, 'Save');
      });
    }
  });
  onForm('person-form', async (mine) => {
    notice($('person-dialog'), '');
    const p = personFor;
    try {
      await api('people/partners', { username: p.username, was: p.partnerDomains, partners: picked($('person-partners')) });
      if (mine()) $('person-dialog').close();
      notice($('page-people'), `Saved ${p.name}'s partners.`);
      await people();
    } catch (e) {
      if (!e.stale || !mine()) { await failed(mine, $('person-dialog'), 'people', e); return; }
      await lookAgain($('person-dialog'), 'people', async () => {
        const was = personFor.partnerDomains;
        personFor = await personNow(personFor);
        pickAgain($('person-dialog'), $('person-partners'), 'partners', partnerItems(partnerChoices), was, personFor.partnerDomains, 'Save');
      });
    }
  });

  $('connect-open').addEventListener('click', openConnect);
  // Another domain typed waits for no answer about the one before.
  $('connect-domain').addEventListener('input', () => {
    letGo($('connect-form'));
    notice($('connect-dialog'), '');
    found = null;
    $('connect-found').hidden = true;
    $('connect-submit').textContent = 'Check';
  });
  onForm('connect-form', async (mine) => {
    const org = found;
    try {
      if (!org) {
        notice($('connect-dialog'), 'Checking the domain record and certificate…');
        const seen = await api('partners/preview', { domain: $('connect-domain').value });
        if (!mine()) return;
        found = seen;
        $('connect-name').textContent = found.name;
        $('connect-where').textContent = `${found.domain} · ${found.server}`;
        $('connect-found').hidden = false;
        $('connect-submit').textContent = 'Connect';
        notice($('connect-dialog'), '');
        return;
      }
      notice($('connect-dialog'), '');
      const res = await api('partners/connect', { domain: org.domain });
      const open = mine();
      if (open) $('connect-dialog').close();
      notice($('page-partners'), res.note || (res.state === 'connected' ? `Connected with ${org.name}.` : `Request sent. ${org.name}'s admin will see it on their Partners page.`));
      await partners();
      if (open) await tryOn('partners', () => openAccess(org, true));
    } catch (e) {
      // A check that no one waits for any more is over.
      if (org || mine()) await failed(mine, $('connect-dialog'), 'partners', e);
    }
  });

  onButton('upd-check', async () => {
    notice($('page-server'), 'Asking GitHub for the latest signed release list…');
    try {
      const u = await api('updates/check', {});
      drawServer(u);
      if (!u.error) notice($('page-server'), u.newer ? `Mohur ${u.latest} is out.` : 'This server runs the latest release.', u.newer ? 'warn' : 'good');
    } catch (e) { notice($('page-server'), e.message, 'bad'); }
  });
  $('ret-erase').addEventListener('change', (ev) => {
    const on = ev.target.checked;
    once('retention', () => saveRetention(retention, { days: retention.days, eraseOnRemoval: on }, on
      ? 'From now on, when you remove someone, their app deletes their conversations the next time it connects.'
      : "From now on, a removed person's app keeps their conversations."));
  });
  $('upd-daily').addEventListener('change', (ev) => once('daily check', async () => {
    const on = ev.target.checked;
    try {
      const u = await api('updates/daily', { daily: on });
      drawServer(u);
      if (!u.error) notice($('page-server'), on ? 'This server now checks once a day.' : 'The daily check is off. It asks only when you press Check now.', 'good');
    } catch (e) {
      ev.target.checked = !on;
      notice($('page-server'), e.message, 'bad');
    }
  }));
  onButton('dom-check', async () => {
    notice($('page-domain'), 'Checking, as a partner would…');
    try {
      const res = await api('domain/check', {});
      // A check DNS gave no answer to changes nothing, the mark included.
      state = await api('state');
      badges();
      domain();
      notice($('page-domain'), res.ok ? 'Verified. Partners can find you now.' : res.problem, res.ok ? '' : res.unsure ? 'warn' : 'bad');
    } catch (e) { notice($('page-domain'), e.message, 'bad'); }
  });
}

wire();
load().catch((e) => {
  delete document.body.dataset.loading;
  document.body.textContent = e.message;
});
