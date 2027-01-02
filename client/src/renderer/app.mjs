// The Mohur window. It draws what the engine reports and asks it to act; it
// has no keys and no network. Every text from elsewhere is set as text.
import { Drafts } from './drafts.mjs';
import { fileKind } from './filetypes.mjs';
import { groupPeople } from './people.mjs';
import { TROUBLE, troubleText, clockText } from './status.mjs';

const m = window.mohur;
const $ = (id) => document.getElementById(id);
const SVG = 'http://www.w3.org/2000/svg';
let snap = { joined: false };
let current = null;
const drafts = new Drafts();
// How many of the open conversation's newest messages are shown: earlier
// ones come SHOWN more at a time, as the person asks. The window gets that
// conversation alone.
const SHOWN = 300;
let shown = SHOWN;
// Each refresh asks for the conversation open then; an answer that comes
// after a later one is left, and earlier messages that come in are not
// animated as new.
let asked = 0;
let quiet = false;
let checked = null;
// A file the person picked and has not sent yet: what the main process
// showed of it, and for whom.
let pending = null;
// Messages already on screen, so only new ones animate in.
let drawnFor = null;
const drawn = new Set();
// The join screen shows an invite, a code from another computer, or the
// number while the person approves this computer there.
let joinView = 'invite';
let shownView = null;
let waitTimer = null;
// Names of this person's devices by number, for the notice of one added.
const deviceLabels = new Map();
let labelsFor = '';

function el(tag, attrs = {}, ...kids) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') n.className = v;
    else if (k.startsWith('data-') || k.startsWith('aria-') || k === 'type' || k === 'title' || k === 'datetime') n.setAttribute(k, v);
    else n[k] = v;
  }
  for (const c of kids) if (c != null) n.append(c);
  return n;
}

// icon draws one of the symbols in index.html.
function icon(name, cls = 'i') {
  const s = document.createElementNS(SVG, 'svg');
  s.setAttribute('class', cls);
  s.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(SVG, 'use');
  use.setAttribute('href', '#' + name);
  s.append(use);
  return s;
}

// fileIcon draws a page with the file's kind on it, from its name alone.
function fileIcon(name) {
  const { kind, label } = fileKind(name);
  const s = document.createElementNS(SVG, 'svg');
  s.setAttribute('class', 'ft');
  s.setAttribute('viewBox', '0 0 38 46');
  s.setAttribute('aria-hidden', 'true');
  s.dataset.kind = kind;
  const part = (tag, attrs) => {
    const n = document.createElementNS(SVG, tag);
    for (const [k, v] of Object.entries(attrs)) n.setAttribute(k, v);
    s.append(n);
    return n;
  };
  part('path', { class: 'ft-page', d: 'M8 1.5h16.5L35.5 12.5v28a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4v-35a4 4 0 0 1 4-4z' });
  part('path', { class: 'ft-fold', d: 'M24.5 1.5V8.5a4 4 0 0 0 4 4h7' });
  part('rect', { class: 'ft-band', x: '0.5', y: '24', width: '30', height: '13', rx: '3.5' });
  const t = part('text', { class: 'ft-label', x: '15.5', y: '33.4', 'text-anchor': 'middle' });
  if (label.length > 3) t.setAttribute('font-size', '7.2');
  t.textContent = label;
  return s;
}

const initials = (name) => name.split(/\s+/).map((w) => w[0] || '').join('').slice(0, 2).toUpperCase();
// Each person keeps one of eight colours, picked from their address.
function hue(address) {
  // FNV-1a, then a final mix: addresses share their domain, so the low bits
  // of a plain hash would hand most people at one company the same colour.
  let h = 0x811c9dc5;
  for (const c of address) h = Math.imul(h ^ c.codePointAt(0), 0x01000193);
  h = Math.imul(h ^ (h >>> 16), 0x45d9f3b);
  h ^= h >>> 16;
  return String((h >>> 0) % 8);
}
function avatar(target, p) {
  target.textContent = initials(p.name);
  target.dataset.hue = hue(p.address);
  return target;
}
const time = (t) => new Date(t).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
// longDay says a date as "10 December", with the year when it is not this one.
function longDay(t) {
  const d = new Date(t);
  const year = d.getFullYear() === new Date().getFullYear() ? {} : { year: 'numeric' };
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'long', ...year });
}
// number sets the six digits both screens show as "482 913", and reads them
// out one by one.
function number(target, n) {
  target.textContent = `${n.slice(0, 3)} ${n.slice(3)}`;
  target.setAttribute('aria-label', n.split('').join(' '));
}
const day = (t) => new Date(t).toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' });
function short(t) {
  if (!t) return '';
  const d = new Date(t);
  return d.toDateString() === new Date().toDateString() ? time(t) : d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' });
}
function size(n) {
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(0) + ' KB';
  return (n / 1024 / 1024).toFixed(1) + ' MB';
}
const statusWords = { sending: 'Sending…', sent: 'Sent', delivered: 'Delivered', read: 'Read', waiting: 'Waiting to send', failed: 'Not sent' };
const statusIcons = { sending: 'i-clock', waiting: 'i-clock', sent: 'i-check', delivered: 'i-checks', read: 'i-checks', failed: 'i-alert' };
// when says a time, with its day when that is not the day of since.
function when(t, since = t) {
  const d = new Date(t);
  return d.toDateString() === new Date(since).toDateString() ? time(t) : `${d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}, ${time(t)}`;
}
// times says when one's own message was sent, delivered and read.
function times(msg) {
  const lines = [`Sent ${time(msg.at)}`];
  if (msg.deliveredAt) lines.push(`Delivered ${when(msg.deliveredAt, msg.at)}`);
  if (msg.readAt) lines.push(`Read ${when(msg.readAt, msg.at)}`);
  return lines.join('\n');
}

async function refresh() {
  const n = ++asked;
  const now = await m.state({ open: current, count: shown });
  if (n !== asked) return;
  snap = now;
  delete document.body.dataset.loading;
  $('join').hidden = snap.joined;
  $('app').hidden = !snap.joined;
  // What was typed goes with the conversations it was typed in.
  if (!snap.joined || snap.removed) { drafts.clear(); $('text').value = ''; }
  if (!snap.joined) {
    document.title = 'Mohur';
    // Joining again: the conversations set aside come back with the same
    // organization, and the person can go back to reading them.
    $('kept').hidden = !snap.kept;
    if (snap.kept) {
      $('kept-text').textContent = snap.kept.empty ? `This computer was part of ${snap.kept.org}. No conversations are left on it.`
        : snap.kept.until ? `Your conversations from ${snap.kept.org} are hidden. They come back if you join ${snap.kept.org} again by ${longDay(snap.kept.until)}; after that they are deleted.`
        : `Your conversations from ${snap.kept.org} are set aside. They come back when you join ${snap.kept.org} again.`;
      $('kept-back').textContent = snap.kept.until || snap.kept.empty ? 'Back' : 'Back to them';
    }
    showJoin(snap.linking ? 'wait' : joinView === 'wait' ? 'link' : joinView);
    return;
  }
  stopWaiting();
  $('me-name').textContent = snap.me.name;
  $('me-org').textContent = snap.me.org;
  $('me-org').title = snap.me.address;
  avatar($('me-avatar'), snap.me);
  // The server asks an app too old for it to update; until then it says so.
  const outdated = Boolean(snap.outdated);
  // A removed app stops for good and says why; its conversations stay,
  // unless its organization chose that it deletes them.
  const removed = Boolean(snap.removed);
  // An app its server does not know says so and offers to join again; it
  // keeps asking, as the server may know it again.
  const unknown = Boolean(snap.unknown) && !removed;
  // What keeps this computer from its server, other than the network.
  const trouble = !removed && !unknown && !outdated && !snap.online && snap.trouble && Object.hasOwn(TROUBLE, snap.trouble.kind) ? snap.trouble : null;
  $('status').toggleAttribute('data-online', snap.online && !outdated && !removed && !unknown);
  $('status').toggleAttribute('data-outdated', (outdated || unknown || Boolean(trouble)) && !removed);
  $('status').toggleAttribute('data-removed', removed);
  $('status-text').textContent = removed ? 'Removed' : unknown ? 'Not known' : outdated ? 'Update needed' : snap.online ? 'Connected' : trouble ? TROUBLE[trouble.kind] : 'Connecting…';
  $('trouble-bar').hidden = !trouble;
  $('trouble-text').textContent = trouble ? troubleText(trouble) : '';
  const off = !removed && !unknown && Number.isFinite(snap.clockOff) ? snap.clockOff : 0;
  $('clock-bar').hidden = !off;
  $('clock-text').textContent = off ? clockText(off) : '';
  $('update-bar').hidden = !outdated || removed || unknown;
  $('full-bar').hidden = !snap.full || removed || unknown;
  $('reopened-bar').hidden = !snap.reopened;
  $('update-text').textContent = snap.outdated || '';
  $('removed-bar').hidden = !removed && !unknown;
  $('removed-text').textContent = snap.held
    ? `${snap.removed} Your conversations on this computer are hidden. They come back if you join again here by ${longDay(snap.held)}; after that they are deleted.`
    : snap.removed || snap.unknown || '';
  // A removed or unknown app has no devices to look at.
  $('devices').hidden = removed || unknown;
  if ((removed || unknown) && $('devices-dialog').open) $('devices-dialog').close();
  drawAdded();
  const unread = snap.people.reduce((n, p) => n + (p.unread || 0), 0);
  document.title = unread ? `(${unread}) Mohur` : 'Mohur';
  drawPeople();
  drawConversation();
  markSeen();
}

// markSeen tells the engine the open conversation was read, when the window
// is actually in front of the person.
function markSeen() {
  if (!snap.joined || !current || !document.hasFocus() || document.visibilityState !== 'visible') return;
  const p = snap.people.find((x) => x.address === current);
  if (p && p.unread) m.read(p.address).catch(() => {});
}

function drawPeople() {
  const q = $('search').value.trim().toLowerCase();
  const list = $('people');
  list.replaceChildren();
  const people = snap.people.filter((p) => !q || p.name.toLowerCase().includes(q) || p.address.includes(q) || p.org.toLowerCase().includes(q));
  // By domain, never by name (S36).
  const order = groupPeople(people.sort((a, b) => (b.lastAt - a.lastAt) || a.name.localeCompare(b.name)), snap.me.org,
    (snap.heldPartners || []).filter((h) => !q || h.domain.includes(q) || h.name.toLowerCase().includes(q)));
  for (const { name, domain, items, held } of order) {
    const own = domain === null;
    list.append(el('p', { class: 'group', title: own ? 'Your colleagues' : held ? `A partner whose key is not confirmed, ${domain}` : `A partner, verified by its domain, ${domain}` },
      own ? null : icon(held ? 'i-alert' : 'i-verified'), name, own ? null : el('span', { class: 'domain' }, domain), held && !items.length ? null : el('span', { class: 'count' }, String(items.length))));
    if (held) {
      list.lastChild.dataset.held = '';
      list.append(el('p', { class: 'group-note' }, held));
    }
    for (const p of items) {
      const preview = el('span', { class: 'preview' }, p.lastOut ? el('span', { class: 'you' }, 'You: ') : null, p.last || p.address);
      const b = el('button', { type: 'button', class: 'person', 'aria-current': String(p.address === current) },
        avatar(el('span', { class: 'avatar', 'aria-hidden': 'true' }), p),
        el('span', { class: 'who' },
          el('span', { class: 'line' }, el('strong', {}, p.name), el('time', {}, short(p.lastAt))),
          el('span', { class: 'line' }, preview,
            p.left ? el('span', { class: 'tag' }, 'Left')
              : p.away ? el('span', { class: 'tag' }, p.unconfirmed ? 'Not confirmed' : 'Not listed')
              : p.blocked ? el('span', { class: 'tag' }, 'Blocked')
              : p.unread ? el('span', { class: 'badge', 'aria-label': `${p.unread} unread` }, p.unread > 99 ? '99+' : String(p.unread)) : null)));
      if (p.unread) b.dataset.unread = '';
      if (p.blocked) b.dataset.blocked = '';
      if (p.left || p.away) b.dataset.left = '';
      b.addEventListener('click', () => {
        if (pending && pending.to !== p.address) dropPending();
        current = p.address;
        showDraft();
        shown = SHOWN;
        drawPeople();
        refresh().then(() => { markSeen(); $('text').focus(); }).catch(() => {});
      });
      list.append(b);
    }
  }
  // A removed app has no one to write to; the bar above says why.
  if (!order.length && (q || !snap.removed)) {
    list.append(el('p', { class: 'empty-list' }, q ? 'No one matches.' : "No one to write to yet. Colleagues appear here when they join, and a partner's people once your admin lets you write to them."));
  }
}

// Messages from one side a few minutes apart sit together as one group.
function together(a, b) {
  return Boolean(a && b) && a.dir === b.dir && a.dir !== 'system' && Math.abs(b.at - a.at) < 3 * 60 * 1000 && day(a.at) === day(b.at);
}

function meta(msg) {
  const words = msg.dir === 'out' ? statusWords[msg.status] || '' : '';
  const out = el('span', { class: 'meta' }, time(msg.at));
  if (msg.dir === 'out' && statusIcons[msg.status]) {
    const sent = ['sent', 'delivered', 'read'].includes(msg.status);
    out.title = sent ? times(msg) : words;
    out.append(icon(statusIcons[msg.status]));
    if (msg.status === 'failed') out.append(words);
    else out.append(el('span', { class: 'visually-hidden' }, sent ? times(msg).replaceAll('\n', ', ') : words));
  }
  return out;
}

function drawConversation() {
  const p = snap.people.find((x) => x.address === current);
  $('conv-empty').hidden = Boolean(p);
  if (!p) {
    // A removed app can only show what it kept, if anything.
    const empty = $('conv-empty');
    empty.querySelector('.title').textContent = !snap.removed ? 'Choose someone to write to.'
      : snap.people.length ? 'Choose a conversation to read.'
      : snap.held ? 'Your conversations are hidden.' : 'No conversations are kept on this computer.';
    empty.querySelector('.sub-text').textContent = snap.removed ? 'This app can no longer send or receive messages.' : 'Everyone in the list is verified by their organization.';
    empty.querySelector('use').setAttribute('href', snap.removed ? '#i-left' : '#i-verified');
  }
  $('conv-head').hidden = !p;
  $('messages').hidden = !p;
  $('composer').hidden = !p || p.blocked || Boolean(p.left) || p.away || Boolean(snap.removed) || Boolean(snap.unknown);
  // A file waits only while it can still be sent to the one it was picked for.
  if (pending && ($('composer').hidden || pending.to !== current)) dropPending();
  $('blocked-bar').hidden = !p || !p.blocked;
  $('left-bar').hidden = !p || !(p.left || p.away);
  const why = p ? drafts.why(p.address) : '';
  $('unsent').hidden = !why;
  if ($('unsent-text').textContent !== why) $('unsent-text').textContent = why;
  closeMenu();
  if (!p) return;
  const first = p.name.split(/\s+/)[0];
  $('blocked-text').textContent = `You blocked ${p.name}. They are not told, and nothing they send is kept.`;
  $('left-text').textContent = p.left ? `${p.name} left ${p.org} on ${p.leftOn}. You can still read this conversation; nothing more can be sent.`
    : p.unconfirmed === 'down' ? `${p.org} has a new key, which this computer could not check, as DNS did not answer about ${p.domain}. Until it can, nothing can be sent, and what they send waits here.`
    : p.unconfirmed ? `${p.org} has a new key, but ${p.domain}'s DNS record does not give it, so this computer does not trust it. Nothing can be sent, and what they send waits here until the key is confirmed.`
    : p.awayOrg ? `${p.org} is not on your list now, so nothing can be sent: your organization is not connected with it, or does not let you write to it. You can still read this conversation.`
    : p.away ? `${p.name} is not on your list now, so nothing can be sent. You can still read this conversation, and write again if they are listed again.` : '';
  $('menu-block-text').textContent = p.blocked ? `Unblock ${first}` : `Block ${first}`;
  $('menu-block').toggleAttribute('data-blocked', Boolean(p.blocked));
  $('conv-chip').toggleAttribute('data-blocked', Boolean(p.blocked || p.left || p.away));
  avatar($('conv-avatar'), p);
  $('conv-name').textContent = p.name;
  $('conv-addr').textContent = `${p.address} · ${p.org}`;
  $('conv-chip-text').textContent = p.left ? 'Left ' + p.org : p.unconfirmed ? 'New key not confirmed' : p.away ? 'Not listed now' : p.blocked ? 'Blocked' : 'Verified by ' + p.domain;
  $('conv-chip').querySelector('use').setAttribute('href', p.left || p.away ? '#i-left' : '#i-verified');
  const box = $('messages');
  const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 80;
  const opened = drawnFor !== p.address;
  if (opened) { drawnFor = p.address; drawn.clear(); reached = ''; fit(); }
  // What had the focus here has it again once the conversation is drawn anew.
  const held = document.activeElement?.closest('#messages .msg[data-key]');
  const inside = held && document.activeElement !== held ? '[data-save]' : '';
  // The organization's choice of how long messages stay is said where they are.
  const kept = snap.retention ? ` ${snap.me.org} deletes messages on this computer after ${snap.retention === 365 ? 'a year' : snap.retention + ' days'}.` : '';
  box.replaceChildren(el('li', { class: 'e2e' }, icon('i-lock'),
    `Encrypted end to end. Only you and ${p.name} can read these messages; no server can.${kept}`));
  if (snap.earlier > 0) {
    const more = el('button', { type: 'button', class: 'secondary' }, 'Show earlier messages');
    more.addEventListener('click', showEarlier);
    box.append(el('li', { class: 'earlier' }, more));
  }
  const list = snap.convs[p.address] || [];
  // When the newest message is one's own and was read, it says when.
  const newest = list.findLast((x) => x.dir !== 'system');
  const seen = newest && newest.dir === 'out' && newest.status === 'read' && newest.readAt ? newest : null;
  let lastDay = '';
  list.forEach((msg, i) => {
    const d = day(msg.at);
    if (d !== lastDay) { box.append(el('li', { class: 'day' }, d)); lastDay = d; }
    if (msg.dir === 'system') { box.append(el('li', { class: 'msg system' }, msg.text)); return; }
    let cls = 'msg ' + msg.dir;
    if (together(list[i - 1], msg)) cls += ' cont';
    if (together(msg, list[i + 1])) cls += ' more';
    if (!opened && !quiet && !drawn.has(msg.id)) cls += ' new';
    drawn.add(msg.id);
    let body;
    if (msg.kind === 'file') {
      const about = el('div', { class: 'file-about' }, el('strong', {}, msg.file.name), el('span', { class: 'size' }, size(msg.file.size)));
      // A program from someone else runs with the person's own rights.
      if (msg.dir === 'in' && msg.file.runs) {
        about.append(el('span', { class: 'file-warn' }, 'This can run a program or change your computer. Open it only if you expected it.'));
      }
      if (msg.file.saveable && msg.file.acts) {
        about.append(el('span', { class: 'file-note' }, 'Mohur adds .download to its name when you save it, so that Windows does nothing with it by itself.'));
      }
      const failed = el('span', { class: 'file-failed', 'data-save-why': msg.id });
      showSaveWhy(failed);
      about.append(failed);
      if (msg.dir === 'in' && !msg.file.saveable) about.append(el('span', { class: 'file-gone' }, 'No longer available'));
      body = el('div', { class: 'file' }, fileIcon(msg.file.name), about);
      if (msg.file.saveable) {
        const save = el('button', { type: 'button', class: 'secondary', 'data-save': msg.id });
        showSave(save);
        save.addEventListener('click', async () => {
          setSave(msg.id, CHECKING);
          try {
            const done = await m.saveFile(p.address, msg.id);
            setSave(msg.id, done ? 'Saved' : '');
            if (done && !done.marked && msg.dir === 'in') toast('Saved. This drive cannot mark a file as coming from someone else, so Windows will not warn you when you open it.', 'bad');
            else if (done && !done.opened) toast(`Saved in ${done.folder}.`);
          } catch (e) {
            setSave(msg.id, '', e.message);
          }
        });
        body.append(save);
      }
    } else {
      body = el('span', { class: 'text' }, msg.text);
    }
    // What came from a device its person no longer has says so: it was on the
    // way when the device was removed, or someone else holds it now.
    const gone = msg.gone ? el('span', { class: 'from-gone' }, `From a device ${msg.dir === 'out' ? 'you' : first} no longer ${msg.dir === 'out' ? 'have' : 'has'}`) : null;
    // A message that was not sent, or waits, says why, where the app knows.
    const reason = msg.reason ? el('span', { class: 'why' }, msg.reason) : null;
    const key = keyOf(msg);
    const bin = el('button', { type: 'button', class: 'bin', title: 'Delete', 'aria-label': 'Delete', tabIndex: -1 }, icon('i-bin'));
    bin.addEventListener('click', () => openDelete(key, false));
    box.append(el('li', { class: cls, 'data-status': msg.status || '', 'data-key': key, tabIndex: -1 }, gone, body, meta(msg), reason, bin));
    if (msg === seen) box.append(el('li', { class: 'seen' }, `Read ${when(msg.readAt, Date.now())}`));
  });
  reach(atKey(reached) || messagesShown().at(-1));
  if (held) {
    const again = atKey(held.dataset.key);
    ((inside && again?.querySelector(inside)) || again)?.focus({ preventScroll: true });
  }
  if (atBottom || opened) box.scrollTop = box.scrollHeight;
}

// ── One message among the others, and deleting it ──

// The messages of a conversation are one stop for the Tab key, at the one
// reached last or the newest; the arrow keys go from one to the next. Each is
// known by who sent it and its id, as the other side chooses its ids.
let reached = '';
const keyOf = (msg) => `${msg.dir} ${msg.id}`;
const messagesShown = () => [...document.querySelectorAll('#messages .msg[data-key]')];
const atKey = (key) => messagesShown().find((li) => li.dataset.key === key);

function reach(li) {
  for (const other of document.querySelectorAll('#messages .msg[tabindex="0"]')) other.tabIndex = -1;
  reached = li ? li.dataset.key : '';
  if (li) li.tabIndex = 0;
}

function moveAmong(ev) {
  const li = ev.target;
  if (!li.matches('.msg[data-key]') || ev.altKey || ev.ctrlKey || ev.metaKey || ev.shiftKey) return;
  const all = messagesShown();
  const at = all.indexOf(li);
  const to = { ArrowUp: all[at - 1], ArrowDown: all[at + 1], Home: all[0], End: all.at(-1) };
  if (ev.key === 'Delete') openDelete(li.dataset.key, true);
  else if (Object.hasOwn(to, ev.key)) to[ev.key]?.focus();
  else return;
  ev.preventDefault();
}

// The message the question is about, and where the focus goes afterwards: to
// the message, or the one beside it once it went, for who came with the keys,
// and to what they write for who came with the mouse.
let deleting = null;

function openDelete(key, keys) {
  const p = snap.people.find((x) => x.address === current);
  const msg = (snap.convs[current] || []).find((x) => keyOf(x) === key);
  if (!p || !msg || $('delete-dialog').open) return;
  const all = messagesShown();
  const at = all.findIndex((li) => li.dataset.key === key);
  deleting = { address: p.address, id: msg.id, mine: msg.dir === 'out', key, keys, beside: (all[at + 1] || all[at - 1])?.dataset.key };
  const first = p.name.split(/\s+/)[0];
  const file = msg.kind === 'file';
  $('delete-title').textContent = `Delete this ${file ? 'file' : 'message'}?`;
  $('delete-what').replaceChildren(...(file ? [fileIcon(msg.file.name), el('strong', {}, msg.file.name)] : [el('p', {}, msg.text)]));
  // A removed app tells no other computer.
  const from = snap.removed ? 'From this computer' : 'From your computers';
  const rest = ['waiting', 'sending'].includes(msg.status) ? `${from}. Mohur stops sending it, unless it has gone already.`
    : msg.status === 'failed' ? `${from}. It was not sent to ${first}.`
    : `${from} only. ${first} keeps it and is not told.`;
  $('delete-me-text').textContent = rest + (file ? ' A copy you saved stays where it is.' : '');
  $('delete-me').disabled = false;
  $('delete-dialog').showModal();
}

async function deleteForMe() {
  const asked = deleting;
  $('delete-me').disabled = true;
  try {
    await m.deleteForMe(asked.address, asked.id, asked.mine);
  } catch (e) {
    toast(e.message, 'bad');
  }
  await refresh().catch(() => {});
  // Unless it was closed meanwhile, and is about another message now.
  if (deleting === asked) $('delete-dialog').close();
}

function afterDelete() {
  // The page hears of a question closed a moment later, and the next one may
  // be open by then.
  if (!deleting || $('delete-dialog').open) return;
  const { key, keys, beside } = deleting;
  deleting = null;
  const li = keys && (atKey(key) || atKey(beside));
  if (li) li.focus({ preventScroll: true });
  else if (!$('composer').hidden) $('text').focus();
}

// What a file's Save button says, by message, and why a file was not saved:
// both are drawn anew whenever something changes in the conversation.
const CHECKING = 'Checking…';
const saves = new Map();
const saveWhys = new Map();
function showSave(button) {
  const says = saves.get(button.dataset.save);
  button.textContent = says || 'Save';
  button.disabled = says === CHECKING;
}
function showSaveWhy(line) {
  line.textContent = saveWhys.get(line.dataset.saveWhy) || '';
  line.hidden = !line.textContent;
}
function setSave(id, says, why) {
  if (says) saves.set(id, says);
  else saves.delete(id);
  if (why) saveWhys.set(id, why);
  else saveWhys.delete(id);
  for (const b of document.querySelectorAll('button[data-save]')) if (b.dataset.save === id) showSave(b);
  for (const l of document.querySelectorAll('[data-save-why]')) if (l.dataset.saveWhy === id) showSaveWhy(l);
}

// showEarlier shows SHOWN more of the open conversation's older messages,
// keeping in place the one the person was looking at.
async function showEarlier() {
  const box = $('messages');
  const fromBottom = box.scrollHeight - box.scrollTop;
  shown += SHOWN;
  quiet = true;
  try { await refresh(); } finally { quiet = false; }
  box.scrollTop = box.scrollHeight - fromBottom;
}

// ── A picked file, waiting for Send or Cancel ──

function showPending(p, held) {
  pending = { to: p.address, token: held.token };
  $('pending-icon').replaceChildren(fileIcon(held.name));
  $('pending-name').textContent = held.name;
  $('pending-name').title = held.name;
  $('pending-to').textContent = `${size(held.size)} · to ${p.name}`;
  $('pending-send').disabled = false;
  $('pending-send').textContent = 'Send file';
  $('pending').hidden = false;
  $('pending-send').focus();
}

function dropPending() {
  if (pending) m.cancelPicked(pending.token).catch(() => {});
  pending = null;
  $('pending').hidden = true;
}

async function sendPending() {
  if (!pending) return;
  const { to, token } = pending;
  $('pending-send').disabled = true;
  $('pending-send').textContent = 'Sending…';
  sayUnsent(to, '');
  try {
    await m.sendPicked(to, token);
  } catch (e) {
    sayUnsent(to, e.message);
  }
  // The main process gives a picked file away once, so either way it is gone.
  if (pending && pending.token === token) { pending = null; $('pending').hidden = true; }
  $('text').focus();
}

// ── What is typed, and why it was not sent ──

// sayUnsent says above the message box why something for this person was not
// sent. It stays until they try again there or press OK.
function sayUnsent(to, why) {
  if (drafts.why(to) === why) return;
  drafts.say(to, why);
  if (current === to) drawConversation();
}

// showDraft puts in the message box what was typed for the open conversation.
function showDraft() {
  $('text').value = drafts.typed(current);
  fit();
}

// fit makes the message box as tall as its text, and Send ready when there is
// something to send.
function fit() {
  const text = $('text');
  text.style.height = 'auto';
  if (text.scrollHeight) text.style.height = Math.min(text.scrollHeight, 200) + 'px';
  $('send').disabled = !text.value.trim();
}

async function sendTyped() {
  const to = current;
  const value = $('text').value;
  if (!value.trim() || !to) return;
  drafts.type(to, '');
  showDraft();
  sayUnsent(to, '');
  let why = '';
  try {
    if (await m.send(to, value)) return;
  } catch (e) {
    why = e.message;
  }
  // An app removed meanwhile keeps nothing of it, and the person may have
  // opened another conversation.
  if (!snap.joined || snap.removed) return;
  drafts.giveBack(to, value);
  if (current === to) showDraft();
  sayUnsent(to, why);
}

// ── Lines that come and go ──

// tell says what went wrong where it can be seen: the bar for it is part of
// the list of people, which the screens to join do not have.
function tell(text) {
  if (snap.joined) toast(text, 'bad');
  else joinProblem(text);
}

function joinProblem(text) {
  $('join-problem').textContent = text;
  $('join-problem').hidden = !text;
  if (text) $('join-problem').scrollIntoView({ block: 'nearest' });
}

let toastTimer;
function toast(text, kind) {
  const t = $('toast');
  t.replaceChildren(icon(kind === 'bad' ? 'i-alert' : 'i-check'), text);
  if (kind) t.dataset.kind = kind;
  else delete t.dataset.kind;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, kind === 'bad' ? 6000 : 2500);
}

// ── The conversation menu: report and block ──

function closeMenu() {
  $('conv-menu').hidden = true;
  $('conv-more').setAttribute('aria-expanded', 'false');
}

function openReport() {
  const p = snap.people.find((x) => x.address === current);
  if (!p) return;
  closeMenu();
  $('report-form').reset();
  $('report-title').textContent = 'Report ' + p.name + ' to your admin';
  $('report-block-text').textContent = 'Also block ' + p.name.split(/\s+/)[0];
  $('report-block').checked = !p.blocked;
  $('report-block').parentElement.hidden = Boolean(p.blocked);
  $('report-notice').textContent = '';
  delete $('report-notice').dataset.kind;
  $('report-dialog').showModal();
}

async function sendReport(ev) {
  ev.preventDefault();
  const p = snap.people.find((x) => x.address === current);
  const reason = ($('report-form').querySelector('input[name=reason]:checked') || {}).value;
  if (!p) return;
  if (!reason) { $('report-notice').textContent = 'Choose a reason.'; $('report-notice').dataset.kind = 'bad'; return; }
  $('report-send').disabled = true;
  try {
    await m.report(p.address, reason, $('report-note').value);
    if ($('report-block').checked && !p.blocked) await m.block(p.address);
    $('report-dialog').close();
    toast('Report sent to your admin.');
  } catch (e) {
    $('report-notice').textContent = e.message;
    $('report-notice').dataset.kind = 'bad';
  }
  $('report-send').disabled = false;
}

async function toggleBlock() {
  const p = snap.people.find((x) => x.address === current);
  closeMenu();
  if (!p) return;
  try {
    if (p.blocked) { await m.unblock(p.address); toast(p.name + ' is unblocked.'); }
    else { await m.block(p.address); toast(p.name + ' is blocked.'); }
  } catch (e) { toast(e.message, 'bad'); }
}

// ── Adding this computer to an account the person already has ──

function showJoin(view) {
  joinView = view;
  $('invite-view').hidden = view !== 'invite';
  $('link-view').hidden = view !== 'link';
  $('wait-view').hidden = view !== 'wait';
  if (view === 'wait') {
    $('wait-org').textContent = snap.linking.org;
    $('wait-domain').textContent = snap.linking.domain;
    const fate = keptFate(snap.linking.keptFate, snap.linking.org, 'Adding this computer to');
    $('wait-kept').hidden = !fate;
    $('wait-kept').textContent = fate;
    number($('wait-number'), snap.linking.number);
    startWaiting();
  } else {
    stopWaiting();
  }
  if (view === shownView) return;
  shownView = view;
  joinProblem('');
  if (view === 'invite') $('join-invite').focus();
  else if (view === 'link') $('link-code').focus();
  else $('wait-again').focus();
}

// keptFate says what joining does to conversations set aside to join again,
// when that is anything but bringing them back.
function keptFate(fate, org, doing) {
  if (!snap.kept) return '';
  if (fate === 'other') return `${doing} ${org} deletes the conversations from ${snap.kept.org} on this computer.`;
  if (fate === 'new-key') return `${org} has a different key from the one this app knew. Go on only if your admin told you the server was set up again.`;
  return '';
}

// startWaiting asks every few seconds whether the person pressed Add on
// their other computer. A code that was refused, cancelled or ran out is
// spent: the code screen comes back and says so.
function startWaiting() {
  if (waitTimer) return;
  const tick = async () => {
    try {
      const r = await m.addedYet();
      $('wait-text').textContent = 'Waiting for you to press Add…';
      delete $('wait-state').dataset.kind;
      if (r.state === 'added') {
        waitTimer = null;
        await refresh();
        return;
      }
    } catch (e) {
      const now = await m.state().catch(() => null);
      if (now && !now.joined && !now.linking) {
        waitTimer = null;
        $('link-notice').textContent = e.message;
        $('link-notice').dataset.kind = 'bad';
        await refresh();
        return;
      }
      // The server cannot be reached for a moment; it is asked again.
      $('wait-text').textContent = e.message;
      $('wait-state').dataset.kind = 'bad';
    }
    if (waitTimer) waitTimer = setTimeout(tick, 3000);
  };
  waitTimer = setTimeout(tick, 1500);
}

function stopWaiting() {
  clearTimeout(waitTimer);
  waitTimer = null;
}

async function askToAdd(ev) {
  ev.preventDefault();
  const notice = $('link-notice');
  $('link-submit').disabled = true;
  notice.textContent = 'Checking the organization and making this computer’s keys…';
  delete notice.dataset.kind;
  try {
    await m.askToAdd($('link-code').value);
    $('link-code').value = '';
    notice.textContent = '';
    await refresh();
  } catch (e) {
    notice.textContent = e.message;
    notice.dataset.kind = 'bad';
  }
  $('link-submit').disabled = false;
}

// ── The person's devices: the list, adding a computer and removing one ──

let devs = null;
// The code shown here while it waits for a new computer, and what answered it.
let code = null;
let codeTimer = null;
let checking = false;
let removing = null;

function pane(name) {
  for (const p of ['list', 'code', 'asked', 'over', 'remove']) $('dv-' + p).hidden = p !== name;
}

function say(id, text, kind) {
  $(id).textContent = text;
  if (kind) $(id).dataset.kind = kind;
  else delete $(id).dataset.kind;
}

async function openDevices(removeId) {
  say('devices-notice', '');
  pane('list');
  if (!$('devices-dialog').open) {
    $('device-list').replaceChildren(el('li', { class: 'device-wait' }, 'Reading your devices…'));
    $('devices-dialog').showModal();
  }
  await loadDevices();
  const d = removeId && devs && devs.devices.find((x) => x.id === removeId);
  if (d) askRemove(d);
}

async function loadDevices() {
  try {
    devs = await m.devices();
  } catch (e) {
    devs = null;
    $('device-list').replaceChildren();
    $('add-computer').disabled = true;
    say('devices-notice', e.message, 'bad');
    return;
  }
  for (const d of devs.devices) deviceLabels.set(d.id, d.label);
  drawDevices();
  drawAdded();
}

function drawDevices() {
  const list = devs.devices;
  const byId = new Map(list.map((d) => [d.id, d]));
  const only = list.length === 1;
  $('device-list').replaceChildren(...list.map((d) => {
    const how = !d.addedBy ? 'Joined with an invite' : byId.has(d.addedBy) ? `Added from ${byId.get(d.addedBy).label}` : 'Added from a device since removed';
    // Every device gives its app's version as it signs in, so one without has
    // not been here since it was added: of two with one name, the one to remove.
    const sub = [d.joined ? `${how}, ${longDay(d.joined)}` : how, d.app ? `Mohur\u00a0${d.app}` : d.this ? '' : 'Not\u00a0connected\u00a0yet'].filter(Boolean).join(' · ');
    let remove = null;
    if (!only) {
      remove = el('button', { type: 'button', class: 'secondary danger-text', 'aria-label': d.this ? 'Remove this computer' : `Remove ${d.label}` }, 'Remove');
      remove.addEventListener('click', () => askRemove(d));
    }
    return el('li', { class: 'device' },
      el('span', { class: 'glyph', 'aria-hidden': 'true' }, icon('i-devices')),
      el('span', { class: 'about' },
        el('span', { class: 'line' }, el('strong', {}, d.label), d.this ? el('span', { class: 'this-tag' }, 'This computer') : null),
        el('span', { class: 'sub' }, sub)),
      remove);
  }));
  const full = list.length >= devs.most;
  $('add-computer').disabled = full;
  if (full) say('devices-notice', `You have ${devs.most} devices, the most one person can have. Remove one to add another.`);
  else if (only) say('devices-notice', 'This is your only device, so it stays. If it is lost, your admin can give you a new one.');
  else say('devices-notice', '');
}

function askRemove(d) {
  removing = d;
  $('remove-title').textContent = d.this ? 'Remove this computer?' : `Remove ${d.label}?`;
  $('remove-text').textContent = d.this
    ? 'Mohur on this computer deletes your keys and conversations at once. Your other devices keep theirs, and you can add this computer again later with a new code.'
    : `${d.label} is signed out at once and gets no more messages. The next time it connects, it deletes your keys on it and hides your conversations, and deletes them after 7 days. If your admin removes it instead, it deletes everything at once.`;
  $('remove-yes').textContent = d.this ? 'Remove this computer' : `Remove ${d.label}`;
  say('remove-notice', '');
  pane('remove');
  $('remove-cancel').focus();
}

async function removeDevice() {
  const d = removing;
  if (!d) return;
  $('remove-yes').disabled = true;
  try {
    await m.removeDevice(d.id);
    removing = null;
    if (d.this) {
      // The bar in the list says the rest.
      $('devices-dialog').close();
      await refresh();
    } else {
      pane('list');
      await loadDevices();
      say('devices-notice', `${d.label} was removed.`, 'good');
    }
  } catch (e) {
    say('remove-notice', e.message, 'bad');
  }
  $('remove-yes').disabled = false;
}

async function showCode() {
  $('add-computer').disabled = true;
  $('over-again').disabled = true;
  try {
    const c = await m.showCode();
    code = { asked: null, adding: false };
    // The line breaks after the domain, never inside the code.
    const cut = c.code.indexOf('/') + 1;
    $('code-text').replaceChildren(el('span', {}, c.code.slice(0, cut)), document.createElement('wbr'), el('span', {}, c.code.slice(cut)));
    codeWaits();
    pane('code');
    $('code-cancel').focus();
    clearInterval(codeTimer);
    codeTimer = setInterval(checkCode, 3000);
  } catch (e) {
    pane('list');
    await loadDevices();
    say('devices-notice', e.message, 'bad');
  }
  $('over-again').disabled = false;
}

// codeWaits says that the code is waiting. It is read out once, not at every
// check.
function codeWaits() {
  const text = 'Waiting for the new computer. The code works for ten minutes.';
  if ($('code-wait').textContent !== text) $('code-wait').textContent = text;
  delete $('code-state').dataset.kind;
}

// checkCode asks what became of the code shown here: a new computer's name
// and the number both screens show, or a code that no longer works. Only the
// server says that it no longer works, never this computer's clock (C39).
async function checkCode() {
  if (!code || checking || code.adding) return;
  const mine = code;
  checking = true;
  try {
    const r = await m.codeAnswered();
    if (code !== mine || mine.adding) return;
    if (r.state === 'over') { codeOver(); return; }
    if (r.state === 'added') { await codeAdded(r.label); return; }
    codeWaits();
    if (r.state === 'asked') {
      $('asked-title').textContent = `Add ${r.label} to your account?`;
      $('asked-add').textContent = `Add ${r.label}`;
      number($('asked-number'), r.number);
      if (!mine.asked) {
        say('asked-notice', '');
        pane('asked');
        $('asked-cancel').focus();
      }
      mine.asked = r.label;
    }
  } catch (e) {
    // The server cannot be reached for a moment; it is asked again.
    if (code !== mine) return;
    $('code-wait').textContent = e.message;
    $('code-state').dataset.kind = 'bad';
  } finally {
    checking = false;
  }
}

function stopCode() {
  clearInterval(codeTimer);
  codeTimer = null;
  code = null;
}

function codeOver() {
  stopCode();
  pane('over');
  $('over-again').focus();
}

// cancelCode ends the code shown here, so nothing is added with it.
function cancelCode() {
  if (code) m.cancelCode().catch(() => {});
  stopCode();
}

async function codeAdded(label) {
  stopCode();
  pane('list');
  await loadDevices();
  say('devices-notice', `${label} was added. It gets your messages from now on.`, 'good');
}

async function approve() {
  const mine = code;
  if (!mine || !mine.asked) return;
  mine.adding = true;
  $('asked-add').disabled = true;
  try {
    await m.approveCode();
    await codeAdded(mine.asked);
  } catch (e) {
    say('asked-notice', e.message, 'bad');
  }
  mine.adding = false;
  $('asked-add').disabled = false;
}

// drawAdded tells of a computer added to this person's account from another
// of their devices, until they say it was them or remove it. One that was
// removed and is back is no one's doing here, so that is not asked.
function drawAdded() {
  const n = snap.joined && !snap.removed && snap.added && snap.added[0];
  $('added-bar').hidden = !n;
  if (!n) return;
  const label = deviceLabels.get(n.device);
  const at = `on ${longDay(n.at)} at ${time(n.at)}`;
  $('added-ok').textContent = n.back ? 'Dismiss' : 'It was me';
  $('added-text').textContent = n.back
    ? `A computer that was removed from your account is back${label ? `: ${label}, ${at}` : ` ${at}`}. Remove it and tell your admin.`
    : label
    ? `A computer was added to your account: ${label}, ${at}. If this was not you, remove it and tell your admin.`
    : `A computer was added to your account ${at}. If this was not you, remove it and tell your admin.`;
  const want = snap.added.map((a) => a.device).join(',');
  if (snap.added.some((a) => !deviceLabels.has(a.device)) && labelsFor !== want) {
    labelsFor = want;
    m.devices().then((r) => {
      for (const d of r.devices) deviceLabels.set(d.id, d.label);
      drawAdded();
    }).catch(() => { labelsFor = ''; });
  }
}

// ── The privacy page and terms of use, as shipped with the app ──

const policyTags = { h1: 'h1', h2: 'h2', h3: 'h3', p: 'p' };

function inlineNodes(parts) {
  return parts.map((p) => {
    if (p.t === 'b') return el('strong', {}, p.v);
    if (p.t === 'code') return el('code', {}, p.v);
    if (p.t === 'link') {
      const where = p.href.replace(/^https:\/\//, '').replace(/\/$/, '');
      return el('span', { title: p.href }, p.v, where === p.v ? null : el('span', { class: 'url' }, ` (${where})`));
    }
    return document.createTextNode(p.v);
  });
}

async function openPolicy(name) {
  joinProblem('');
  try {
    const blocks = await m.policy(name);
    const nodes = blocks.map((b, i) => (b.t === 'ul'
      ? el('ul', {}, ...b.items.map((item) => el('li', {}, ...inlineNodes(item))))
      : policyTags[b.t] && el(policyTags[b.t], i === 0 ? { id: 'policy-title' } : {}, ...inlineNodes(b.inline))));
    $('policy-body').replaceChildren(...nodes.filter(Boolean));
    $('policy-dialog').showModal();
    $('policy-body').scrollTop = 0;
  } catch (e) {
    tell(e.message);
  }
}

function wire() {
  document.addEventListener('click', (ev) => {
    const b = ev.target.closest('[data-policy]');
    if (b) openPolicy(b.dataset.policy);
  });
  $('policy-close').addEventListener('click', () => $('policy-dialog').close());
  $('to-link').addEventListener('click', () => { say('link-notice', ''); showJoin('link'); });
  $('to-invite').addEventListener('click', () => showJoin('invite'));
  $('link-form').addEventListener('submit', askToAdd);
  $('wait-again').addEventListener('click', async () => {
    stopWaiting();
    await m.forgetLink().catch(() => {});
    joinView = 'link';
    say('link-notice', '');
    await refresh();
  });
  $('devices').addEventListener('click', () => openDevices());
  $('devices-close').addEventListener('click', () => $('devices-dialog').close());
  $('devices-dialog').addEventListener('close', cancelCode);
  $('add-computer').addEventListener('click', showCode);
  $('code-cancel').addEventListener('click', async () => { cancelCode(); pane('list'); await loadDevices(); });
  $('asked-cancel').addEventListener('click', async () => { cancelCode(); pane('list'); await loadDevices(); });
  $('asked-add').addEventListener('click', approve);
  $('over-back').addEventListener('click', async () => { pane('list'); await loadDevices(); });
  $('over-again').addEventListener('click', showCode);
  $('remove-cancel').addEventListener('click', () => { removing = null; pane('list'); $('add-computer').focus(); });
  $('remove-yes').addEventListener('click', removeDevice);
  $('reopened-ok').addEventListener('click', () => {
    $('reopened-bar').hidden = true;
    m.reopenedSeen().catch((e) => toast(e.message, 'bad'));
  });
  $('added-ok').addEventListener('click', () => {
    const n = snap.added && snap.added[0];
    if (n) m.dismissNotice(n.id).catch((e) => toast(e.message, 'bad'));
  });
  $('added-remove').addEventListener('click', () => {
    const n = snap.added && snap.added[0];
    if (n) openDevices(n.device);
  });
  m.onLink(checkCode);
  // Joining again sets the conversations aside; the person confirms first.
  $('join-again').addEventListener('click', () => {
    $('again-kept').textContent = snap.held
      ? `Your conversations stay hidden on this computer until ${longDay(snap.held)}, and come back once you have joined ${snap.me.org} again. Your admin gives you a new invite, or another of your computers shows a code.`
      : snap.talked
        ? `Your conversations stay on this computer, set aside until you have joined ${snap.me.org} again. Messages still waiting to go out are not sent.`
        : 'No conversations are left on this computer to bring back.';
    $('again-dialog').showModal();
  });
  $('again-cancel').addEventListener('click', () => $('again-dialog').close());
  $('again-yes').addEventListener('click', async () => {
    $('again-dialog').close();
    try {
      await m.joinAgain();
      showJoin('invite');
    } catch (e) {
      tell(e.message);
    }
    await refresh();
  });
  $('kept-back').addEventListener('click', async () => {
    joinProblem('');
    try { await m.backToKept(); } catch (e) { tell(e.message); }
    await refresh();
  });
  $('join-invite').addEventListener('input', () => {
    checked = null;
    $('join-found').hidden = true;
    $('join-submit').textContent = 'Check invite';
    $('join-notice').textContent = '';
  });
  $('join-form').addEventListener('submit', async (ev) => {
    ev.preventDefault();
    const text = $('join-invite').value;
    const notice = $('join-notice');
    $('join-submit').disabled = true;
    try {
      if (!checked) {
        notice.textContent = 'Checking the organization…';
        delete notice.dataset.kind;
        checked = await m.previewInvite(text);
        $('join-org').textContent = checked.name;
        $('join-domain').textContent = checked.domain;
        $('join-found').hidden = false;
        // Joining another organization deletes the conversations set aside.
        $('join-submit').textContent = checked.keptFate === 'other' ? 'Delete them and join ' + checked.name : 'Join ' + checked.name;
        notice.textContent = keptFate(checked.keptFate, checked.name, 'Joining');
        if (notice.textContent) notice.dataset.kind = 'bad';
      } else {
        notice.textContent = 'Making your keys and joining…';
        await m.join(text);
        await refresh();
      }
    } catch (e) {
      notice.textContent = e.message;
      notice.dataset.kind = 'bad';
      checked = null;
      $('join-found').hidden = true;
      $('join-submit').textContent = 'Check invite';
    }
    $('join-submit').disabled = false;
  });

  // Refresh reads colleagues and partners' people again at once. The list
  // also updates by itself; this is for when someone wants to be sure.
  $('refresh').addEventListener('click', async () => {
    const b = $('refresh');
    if (b.hasAttribute('data-busy')) return;
    b.setAttribute('data-busy', '');
    b.disabled = true;
    const started = Date.now();
    let failed = false;
    try { await m.refresh(); } catch { failed = true; }
    // Keep the turn visible for a moment, so the click reads as done.
    await new Promise((r) => setTimeout(r, Math.max(0, 700 - (Date.now() - started))));
    b.removeAttribute('data-busy');
    b.disabled = false;
    if (failed) toast('Your server could not be reached. Try again in a moment.', 'bad');
    else toast('The list is up to date.');
  });

  $('search').addEventListener('input', drawPeople);
  const text = $('text');
  text.addEventListener('input', () => { if (current) drafts.type(current, text.value); fit(); });
  text.addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); $('composer').requestSubmit(); }
  });
  $('composer').addEventListener('submit', (ev) => { ev.preventDefault(); sendTyped(); });
  $('unsent-ok').addEventListener('click', () => { sayUnsent(current, ''); text.focus(); });
  $('attach').addEventListener('click', async () => {
    if (!current) return;
    const to = current;
    sayUnsent(to, '');
    try {
      const held = await m.pickFile(to);
      const p = snap.people.find((x) => x.address === to);
      if (!held) return;
      if (current !== to || !p) { m.cancelPicked(held.token).catch(() => {}); return; }
      showPending(p, held);
    } catch (e) {
      sayUnsent(to, e.message);
    }
  });
  $('pending-send').addEventListener('click', sendPending);
  $('pending-cancel').addEventListener('click', () => { dropPending(); $('text').focus(); });
  $('pending').addEventListener('keydown', (ev) => { if (ev.key === 'Escape') { ev.preventDefault(); dropPending(); $('text').focus(); } });
  $('conv-more').addEventListener('click', (ev) => {
    ev.stopPropagation();
    const open = $('conv-menu').hidden;
    $('conv-menu').hidden = !open;
    $('conv-more').setAttribute('aria-expanded', String(open));
    if (open) $('menu-report').focus();
  });
  document.addEventListener('click', (ev) => { if (!ev.target.closest('.more')) closeMenu(); });
  document.addEventListener('keydown', (ev) => { if (ev.key === 'Escape' && !$('conv-menu').hidden) { closeMenu(); $('conv-more').focus(); } });
  $('menu-report').addEventListener('click', openReport);
  $('menu-block').addEventListener('click', toggleBlock);
  $('unblock').addEventListener('click', toggleBlock);
  $('report-form').addEventListener('submit', sendReport);
  $('report-cancel').addEventListener('click', () => $('report-dialog').close());
  const messages = $('messages');
  messages.addEventListener('keydown', moveAmong);
  messages.addEventListener('focusin', (ev) => { const li = ev.target.closest('.msg[data-key]'); if (li) reach(li); });
  // A right click on what is selected is about the selection.
  messages.addEventListener('contextmenu', (ev) => {
    const li = ev.target.closest('.msg[data-key]');
    if (!li || !window.getSelection().isCollapsed) return;
    ev.preventDefault();
    openDelete(li.dataset.key, ev.button !== 2);
  });
  $('delete-me').addEventListener('click', deleteForMe);
  $('delete-dialog').addEventListener('close', afterDelete);
  window.addEventListener('focus', markSeen);
  m.onUpdate(() => refresh().catch(() => {}));
}

wire();
refresh().catch((e) => { delete document.body.dataset.loading; document.body.textContent = e.message; });
