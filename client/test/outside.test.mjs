// What reaches the installed app from outside: the environment and the command
// line it was started with (S40, S64), and what its window may ask for.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { expected, forgetSettings } from '../src/core/outside.mjs';
import { PAGE, pageFile, servePage } from '../src/core/page.mjs';

const client = path.resolve(import.meta.dirname, '..');
const renderer = path.join(client, 'src', 'renderer');

test('every setting that the shipped libraries read is taken out of the environment', () => {
  const modules = path.join(client, 'node_modules');
  const platform = fs.readdirSync(path.join(modules, '@signalapp')).filter((d) => d.startsWith('libsignal-client-'));
  assert.ok(platform.length > 0, 'libsignal for this system is installed');
  const files = [
    ...['index.js', 'node-gyp-build.js'].map((f) => path.join(modules, 'node-gyp-build', f)),
    ...platform.map((d) => path.join(modules, '@signalapp', d, 'index.js')),
    ...fs.readdirSync(path.join(modules, '@signalapp', 'libsignal-client', 'dist'), { recursive: true })
      .filter((f) => f.endsWith('.js')).map((f) => path.join(modules, '@signalapp', 'libsignal-client', 'dist', f)),
  ];
  const names = new Set();
  for (const file of files) {
    for (const [, after] of fs.readFileSync(file, 'utf8').matchAll(/process\.env\b(.{0,60})/g)) {
      const name = /^\.(\w+)/.exec(after)?.[1] ?? (after.startsWith(`[name + '_PREBUILD']`) ? '@SIGNALAPP/LIBSIGNAL_CLIENT_WIN32_PREBUILD' : null);
      assert.ok(name, `${path.relative(client, file)} reads the environment in a new way: process.env${after}`);
      names.add(name);
    }
  }
  for (const known of ['LIBSIGNAL_TESTING', 'PREBUILDS_ONLY', 'npm_config_arch']) assert.ok(names.has(known), `${known} was found`);
  const env = Object.fromEntries([...names].map((n) => [n, '1']));
  forgetSettings(env);
  assert.deepEqual(Object.keys(env), []);
});

test('the settings of Node, Electron and the lab go too, and what Windows gives every program stays', () => {
  const kept = { Path: 'C:\\Windows', APPDATA: 'a', LOCALAPPDATA: 'b', SystemRoot: 'c', TEMP: 'd', USERNAME: 'e', HTTPS_PROXY: 'f', NODE: 'g', LIBCACHE: 'h' };
  const env = { ...kept, NODE_OPTIONS: '1', NODE_EXTRA_CA_CERTS: '1', Node_Tls_Reject_Unauthorized: '0', NODE_COMPILE_CACHE: '1', ELECTRON_RUN_AS_NODE: '1', MOHUR_RESOLVER: '1', mohur_extra_ca: '1' };
  forgetSettings(env);
  assert.deepEqual(env, kept);
});

test('the installed app starts with a profile’s name or nothing, and with no switch of Chromium’s', () => {
  for (const args of [[], ['--profile=aylin'], ['--profile=A1']]) assert.equal(expected(args), true, args.join(' '));
  for (const args of [
    ['--remote-debugging-port=9222'], ['/remote-debugging-port=9222'], ['/Remote-Debugging-Port=9222'], [' --remote-debugging-port=9222'],
    ['--inspect'], ['--gpu-launcher=calc.exe'], ['--no-sandbox'], ['--'], [''], ['aylin'], ['C:\\x\\app.asar'],
    ['--profile=aylin', '--no-sandbox'], ['--no-sandbox', '--profile=aylin'], ['--profile=aylin', '--profile=murad'],
    ['--profile='], ['--profile=../x'], ['--profile=aylin '], ['--profile=aylin\n--no-sandbox'], ['--profile=' + 'a'.repeat(33)], ['--Profile=aylin'],
  ]) assert.equal(expected(args), false, JSON.stringify(args));
});

test('the installed app looks at both before anything else of its own is read', () => {
  const main = fs.readFileSync(path.join(client, 'src', 'main.mjs'), 'utf8');
  const imports = [...main.matchAll(/^import .*?'([^']+)';$/gm)].map((m) => m[1]);
  assert.equal(imports[0], './installed.mjs');
  const installed = fs.readFileSync(path.join(client, 'src', 'installed.mjs'), 'utf8');
  assert.deepEqual([...installed.matchAll(/^import .*?'([^']+)';$/gm)].map((m) => m[1]), ['electron', './core/outside.mjs']);
  assert.doesNotMatch(fs.readFileSync(path.join(client, 'src', 'core', 'outside.mjs'), 'utf8'), /^import /m);
});

test('the window is given its own files, each as what it is, and no other', async () => {
  const serve = servePage(renderer, fs.promises.readFile);
  const types = { '.html': 'text/html', '.css': 'text/css', '.mjs': 'text/javascript', '.woff2': 'font/woff2' };
  for (const name of fs.readdirSync(renderer)) {
    const res = await serve(new Request('mohur://app/' + name));
    assert.equal(res.status, 200, name);
    assert.equal(res.headers.get('content-type').split(';')[0], types[path.extname(name)], name);
    assert.ok(Buffer.from(await res.arrayBuffer()).equals(fs.readFileSync(path.join(renderer, name))), name);
  }
  assert.deepEqual(pageFile('GET', PAGE), { name: 'index.html', type: 'text/html; charset=utf-8' });
  for (const url of [
    'mohur://app/', 'mohur://app/../main.mjs', 'mohur://app/..%2fmain.mjs', 'mohur://app/..\\main.mjs', 'mohur://app/core/engine.mjs', 'mohur://app//index.html',
    'mohur://app/index.html?x', 'mohur://app/index.html#x', 'mohur://app/index.html\n', 'mohur://app/index.html:stream', 'mohur://app/index.constructor', 'mohur://app/.html',
    'mohur://other/index.html', 'mohur://app:1/index.html', 'https://app/index.html', 'file:///C:/index.html', '',
  ]) assert.equal(pageFile('GET', url), null, JSON.stringify(url));
  assert.equal(pageFile('POST', PAGE), null);
  assert.equal((await serve({ method: 'GET', url: 'mohur://app/none.mjs' })).status, 404);
  assert.equal((await serve({ method: 'GET', url: 'mohur://app/../main.mjs' })).status, 404);
});
