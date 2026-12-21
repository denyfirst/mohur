// The window's page and what it keeps while one writes: a text stays with
// the person it is for (sent to someone else, it would tell them what was
// meant for another), so does the reason it was not sent (C99), and every
// element and icon the window names is on the page, and none is left over
// (C16, C111, C131).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { test } from 'node:test';
import { Drafts } from '../src/renderer/drafts.mjs';

const sona = 'sona@gamma.example';
const leyla = 'leyla@beta.example';

test('what is typed for one person is only ever theirs', () => {
  const d = new Drafts();
  assert.equal(d.typed(sona), '');
  d.type(sona, 'Only for Sona');
  assert.deepEqual([d.typed(sona), d.typed(leyla)], ['Only for Sona', '']);
  d.type(leyla, 'Salam');
  d.type(sona, '');
  assert.deepEqual([d.typed(sona), d.typed(leyla)], ['', 'Salam']);
  // Names that an object would find on its own are people like any other.
  assert.deepEqual([d.typed('constructor'), d.why('__proto__')], ['', '']);
});

test('a text that was not sent comes back to where it was typed, in order, and nothing typed since is lost', () => {
  const d = new Drafts();
  d.giveBack(sona, 'First');
  assert.deepEqual([d.typed(sona), d.typed(leyla)], ['First', '']);
  // Typed on after it came back, and two more that fail.
  d.type(sona, 'First\nThird');
  d.giveBack(sona, 'Second');
  assert.equal(d.typed(sona), 'First\nSecond\nThird');

  // What came back was sent again or changed: the next goes before what is there.
  d.type(sona, '');
  d.type(sona, 'New words');
  d.giveBack(sona, 'Fourth');
  assert.equal(d.typed(sona), 'Fourth\nNew words');
  d.type(sona, 'Fourth, changed');
  d.giveBack(sona, 'Fifth');
  assert.equal(d.typed(sona), 'Fifth\nFourth, changed');

  // Blanks alone are nothing to keep.
  d.type(leyla, '  \n');
  d.giveBack(leyla, 'Hello');
  assert.equal(d.typed(leyla), 'Hello');
});

test('why something was not sent is said to the person it was for, until it is taken away', () => {
  const d = new Drafts();
  d.say(sona, 'Files can be up to 100 MB.');
  d.type(sona, 'Still typing');
  assert.deepEqual([d.why(sona), d.why(leyla)], ['Files can be up to 100 MB.', '']);
  d.say(sona, '');
  assert.deepEqual([d.why(sona), d.typed(sona)], ['', 'Still typing']);

  // An app that is removed, or joins again, keeps none of it.
  d.say(sona, 'Refused.');
  d.giveBack(leyla, 'Hello');
  d.clear();
  assert.deepEqual([d.typed(sona), d.typed(leyla), d.why(sona)], ['', '', '']);
  d.type(leyla, 'Hello\nagain');
  d.giveBack(leyla, 'Later');
  assert.equal(d.typed(leyla), 'Later\nHello\nagain');
});

test('every element, icon and style the window names is on its page, and no icon is left over', () => {
  const dir = new URL('../src/renderer/', import.meta.url);
  const read = (name) => fs.readFileSync(new URL(name, dir), 'utf8');
  const page = read('index.html');
  const code = fs.readdirSync(dir).filter((f) => f.endsWith('.mjs')).map(read).join('\n');
  const ids = [...page.matchAll(/\sid="([\w-]+)"/g)].map((m) => m[1]);
  assert.equal(new Set(ids).size, ids.length, 'an id is used twice');
  const named = [...code.matchAll(/\$\('([\w-]+)'\)/g)].map((m) => m[1]);
  assert.ok(named.length > 100);
  assert.deepEqual(named.filter((id) => !ids.includes(id)), []);
  const icons = [...page.matchAll(/<symbol id="([\w-]+)"/g)].map((m) => m[1]);
  const drawn = new Set([...page.matchAll(/href="#([\w-]+)"/g), ...code.matchAll(/'#?(i-[\w-]+)'/g)].map((m) => m[1]));
  assert.deepEqual([[...drawn].filter((i) => !icons.includes(i)), icons.filter((i) => !drawn.has(i))], [[], []]);
});
