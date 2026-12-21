// What the window lists and says: people grouped by domain, never by name
// (S36), and the words for what keeps this computer from its server and for
// a clock that is off (C101).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { groupPeople } from '../src/renderer/people.mjs';
import { TROUBLE, troubleText, clockText } from '../src/renderer/status.mjs';

const p = (name, domain, org, own = false) => ({ name, address: `${name.toLowerCase()}@${domain}`, domain, org, own });
const shown = (groups) => groups.map((g) => [g.name, g.domain, g.items.map((x) => x.address)]);

test('a partner that calls itself by this organization\'s name, or another partner\'s, is listed apart, under its domain', () => {
  const people = [
    p('Leyla', 'evil.test', 'Beta LLC'),
    p('Leyla', 'beta.test', 'Beta LLC', true),
    p('Rauf', 'gamma2.test', 'Gamma LLC'),
    p('Sona', 'gamma.test', 'Gamma LLC'),
    p('Murad', 'gamma.test', 'Gamma LLC'),
    p('Aysel', 'beta.test', 'Beta LLC', true),
  ];
  assert.deepEqual(shown(groupPeople(people, 'Beta LLC')), [
    ['Beta LLC', null, ['leyla@beta.test', 'aysel@beta.test']],
    ['Beta LLC', 'evil.test', ['leyla@evil.test']],
    ['Gamma LLC', 'gamma.test', ['sona@gamma.test', 'murad@gamma.test']],
    ['Gamma LLC', 'gamma2.test', ['rauf@gamma2.test']],
  ]);
});

test('colleagues are told by the engine\'s own mark, not by a name', () => {
  // A partner's people never join this organization's group, whatever they
  // or their organization are called; nor do colleagues go anywhere else.
  const groups = groupPeople([p('Kamran', 'alpha.test', 'Zeta LLC', true), p('Kamran', 'zeta.test', 'Zeta LLC')], 'Zeta LLC');
  assert.deepEqual(shown(groups), [['Zeta LLC', null, ['kamran@alpha.test']], ['Zeta LLC', 'zeta.test', ['kamran@zeta.test']]]);
});

test('what keeps this computer from its server is said by kind, with the server\'s words and this computer\'s date and year', () => {
  assert.deepEqual(TROUBLE, { refused: 'Refused', key: 'Key changed', date: 'Certificate problem', certificate: 'Certificate problem' });
  assert.match(troubleText({ kind: 'refused', text: 'This device is no longer part of the organization.' }),
    /^Your server refuses this computer: This device is no longer part of the organization\. Mohur asks again/);
  assert.match(troubleText({ kind: 'refused' }), /: Refused\. Mohur/);
  assert.match(troubleText({ kind: 'key' }), /key other than the one this computer joined with/);
  const year = new Date().getFullYear();
  const date = troubleText({ kind: 'date', date: new Date(year, 2, 9, 12).getTime() });
  assert.ok(date.includes(String(year)), 'the year is given even when it is this one: ' + date);
  assert.match(date, /set this computer's clock right/);
  assert.match(troubleText({ kind: 'certificate' }), /does not trust the certificate/);
});

test('a clock off is said in minutes, hours or days, ahead or behind', () => {
  const said = (ms) => clockText(ms).replace(/ your server's\..*$/, '');
  const MIN = 60000;
  assert.equal(said(5 * MIN), "This computer's clock is 5 minutes ahead of");
  assert.equal(said(-26 * MIN), "This computer's clock is 26 minutes behind");
  assert.equal(said(89 * MIN), "This computer's clock is 89 minutes ahead of");
  assert.equal(said(90 * MIN), "This computer's clock is about 2 hours ahead of");
  assert.equal(said(-(3 * 60 + 2) * MIN), "This computer's clock is about 3 hours behind");
  assert.equal(said(47 * 60 * MIN), "This computer's clock is about 47 hours ahead of");
  assert.equal(said(48 * 60 * MIN), "This computer's clock is about 2 days ahead of");
  assert.equal(said(-400 * 24 * 60 * MIN), "This computer's clock is about 400 days behind");
  assert.match(clockText(5 * MIN), /Times on messages, here and on those you send, follow this computer's clock\./);
});
