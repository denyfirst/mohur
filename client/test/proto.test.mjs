// Names as the app takes them, beside internal/proto on the server's side.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import { test } from 'node:test';
import { domainOK, parseAddress, parseTXT } from '../src/core/proto.mjs';

// The names of TestDomainRefusesWhatURLsTakeForAnAddress, in lowercase ASCII.
const addresses = ['127.1', '10.1', '0.0000', '0x7f.1', '1.0x7f000001', 'example.0x', 'example.0xff', 'example.123', 'a.b.0', '127.0.0.1'];
const names = ['127.example', '1.2.3.example', '0x7f.example', 'example.0xg', 'example.x0', 'example.1a', 'example.xn--p1ai', '123.az', 'alpha.example'];

test('a name that URLs take for an IP address is no domain', () => {
  const key = Buffer.alloc(32).toString('base64url');
  for (const d of addresses) {
    assert.equal(domainOK(d), false, d);
    assert.throws(() => parseAddress('aylin@' + d), /invalid address/, d);
    assert.throws(() => parseTXT([`v=mohur1 server=${d} key=${key}`], d), d);
  }
  for (const d of names) {
    assert.equal(domainOK(d), true, d);
    assert.deepEqual(parseAddress('aylin@' + d), { user: 'aylin', domain: d });
  }
});

test('a URL with a domain in it leads to that domain', () => {
  // Labels of digits, of 0x and hexadecimal, and of letters, by chance.
  const letters = '0123456789abcdefx-';
  for (let i = 0; i < 20000; i++) {
    const random = [...crypto.randomBytes(8)];
    const d = random.map((n, at) => (at && n % 4 === 0 ? '.' : letters[n % letters.length])).join('');
    if (!domainOK(d)) continue;
    let host = 'no URL';
    try { host = new URL(`https://${d}/`).hostname; } catch { /* the name is not one a URL takes */ }
    assert.equal(host, d);
  }
});
