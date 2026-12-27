// The check that every build of the Windows package must pass
// (packaging/windows/check-package.mjs), held against a small package made
// here: a good one passes, and each way to go wrong is named.
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { after, test } from 'node:test';
import { problems } from '../../packaging/windows/check-package.mjs';

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-package-'));
after(() => fs.rmSync(tmp, { recursive: true, force: true }));
const WIN32 = 'node_modules/@signalapp/libsignal-client-win32';
const LIBRARY = `${WIN32}/prebuilds/win32-x64/@signalapp+libsignal-client.node`;
const sha256 = (data) => crypto.createHash('sha256').update(data).digest('hex');

function write(dir, files) {
  for (const [name, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(dir, name)), { recursive: true });
    fs.writeFileSync(path.join(dir, name), text);
  }
}

// What the app is built from, with files that stay behind.
const source = path.join(tmp, 'source');
const inside = {
  'package.json': '{"name":"mohur-desktop","version":"0.2.0"}',
  'src/main.mjs': 'main', 'src/preload.cjs': 'preload', 'src/core/net.mjs': 'net', 'src/renderer/index.html': 'page',
  'assets/mohur-256.png': 'icon',
  'node_modules/@signalapp/libsignal-client/package.json': '{}', 'node_modules/@signalapp/libsignal-client/zkgroup.js': 'zk',
  'node_modules/@signalapp/libsignal-client/dist/index.js': 'index', 'node_modules/@signalapp/libsignal-client/dist/zkgroup/a.js': 'a',
  [`${WIN32}/package.json`]: '{}', [`${WIN32}/index.js`]: 'load',
  'node_modules/node-gyp-build/package.json': '{}', 'node_modules/node-gyp-build/index.js': 'i', 'node_modules/node-gyp-build/node-gyp-build.js': 'n', 'node_modules/node-gyp-build/LICENSE': 'MIT',
};
// What people can read, and the file each is.
const pages = {
  'licenses/LICENSE': 'LICENSE', 'licenses/README.md': 'docs/third-party/README.md', 'licenses/electron-LICENSE.txt': 'docs/third-party/electron-LICENSE.txt',
  'licenses/libsignal-acknowledgments.md': 'client/node_modules/@signalapp/libsignal-client/dist/acknowledgments.md',
  'licenses/node-gyp-build-LICENSE.txt': 'docs/third-party/node-gyp-build-LICENSE.txt', 'licenses/schibsted-grotesk-LICENSE.txt': 'docs/third-party/schibsted-grotesk-LICENSE.txt',
  'policies/privacy.md': 'docs/policies/privacy.md', 'policies/terms.md': 'docs/policies/terms.md',
};
const electron = { 'ffmpeg.dll': 'dll', 'locales/en-US.pak': 'English', 'electron_wer.dll': 'reports', 'LICENSE': 'MIT' };
const pictures = { 'StoreLogo.scale-100.png': 'logo', 'Square44x44Logo.targetsize-16.png': 'small' };
write(path.join(source, 'packaging/windows/build/appx'), pictures);
write(source, Object.fromEntries(Object.values(pages).map((from) => [from, `the words of ${from}`])));
write(path.join(source, 'client/node_modules/electron/dist'), { ...electron, 'electron.exe': 'MZ', 'locales/az.pak': 'other language' });
write(path.join(source, 'client'), {
  ...inside, [LIBRARY]: 'x64 library',
  'assets/mohur.svg': 'drawing', 'test/net.test.mjs': 'test', 'node_modules/zod/index.js': 'zod', 'node_modules/@signalapp/libsignal-client/dist/index.d.ts': 'types',
  'node_modules/node-gyp-build/bin.js': 'tool', [`${WIN32}/testing/prebuilds/win32-x64/@signalapp+libsignal-client.node`]: 'test library',
});

const MANIFEST = `<?xml version="1.0" encoding="utf-8"?>
<!--suppress XmlUnusedNamespaceDeclaration -->
<Package xmlns:rescap="http://schemas.microsoft.com/appx/manifest/foundation/windows10/restrictedcapabilities">
  <Identity Name="Denyfirst.Mohur"
    Publisher="CN=Mohur Test"
    Version="0.2.0.0" />
  <Capabilities>
  <rescap:Capability Name="runFullTrust"/>
</Capabilities>
  <Applications>
    <Application Id="Mohur" Executable="app\\Mohur.exe" EntryPoint="Windows.FullTrustApplication">
    </Application>
  </Applications>
</Package>`;

// make writes a package as build.ps1 unpacks it. change may alter its parts.
let n = 0;
function make(change = () => {}) {
  const p = {
    inside: { ...inside }, outside: { [LIBRARY]: 'x64 library' }, fuses: '000011001', version: 1, sentinels: 1, entry: () => {}, exeHash: (h) => h,
    beside: Object.fromEntries(Object.entries(pages).map(([name, from]) => [name, `the words of ${from}`])),
    theirs: { 'ffmpeg.dll': 'dll', 'locales/en-US.pak': 'English', 'Mohur_wer.dll': 'reports', 'LICENSE.electron.txt': 'MIT' },
    around: { 'AppxManifest.xml': MANIFEST, 'AppxBlockMap.xml': 'x', '[Content_Types].xml': 'x', 'resources.pri': 'x', 'resources.scale-200.pri': 'x',
      ...Object.fromEntries(Object.entries(pictures).map(([name, text]) => ['assets/' + name, text])) },
  };
  change(p);
  const list = { files: {} }, data = [];
  let offset = 0;
  const put = (name, entry) => {
    const parts = name.split('/');
    let dir = list;
    for (const part of parts.slice(0, -1)) dir = dir.files[part] ??= { files: {} };
    dir.files[parts.at(-1)] = entry;
  };
  for (const [name, text] of Object.entries(p.inside)) {
    const bytes = Buffer.from(text);
    const e = { size: bytes.length, offset: String(offset), integrity: { algorithm: 'SHA256', hash: sha256(bytes), blockSize: 4194304, blocks: [sha256(bytes)] } };
    p.entry(name, e);
    put(name, e);
    data.push(bytes);
    offset += bytes.length;
  }
  for (const [name, text] of Object.entries(p.outside)) put(name, { size: text.length, unpacked: true, integrity: { algorithm: 'SHA256', hash: sha256(text) } });
  const json = Buffer.from(JSON.stringify(list)), room = Math.ceil(json.length / 4) * 4, head = Buffer.alloc(16);
  [4, room + 8, room + 4, json.length].forEach((v, i) => head.writeUInt32LE(v, i * 4));
  const payload = path.join(tmp, `package${++n}`), dir = path.join(payload, 'app');
  const wire = Buffer.concat([Buffer.from('dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX'), Buffer.from([p.version, p.fuses.length]), Buffer.from(p.fuses)]);
  write(dir, {
    'Mohur.exe': Buffer.concat([Buffer.from('MZ'), ...Array(p.sentinels).fill(wire), Buffer.from(`[{"file":"resources\\\\app.asar","alg":"SHA256","value":"${p.exeHash(sha256(json))}"}]`)]),
    'resources/app.asar': Buffer.concat([head, json, Buffer.alloc(room - json.length), ...data]),
    ...Object.fromEntries(Object.entries(p.outside).map(([name, text]) => [`resources/app.asar.unpacked/${name}`, text])),
    ...Object.fromEntries(Object.entries(p.beside).map(([name, text]) => [`resources/${name}`, text])),
    ...p.theirs,
  });
  write(payload, p.around);
  return problems(payload, source);
}

// manifest makes one whose manifest has `to` in place of `from`.
const manifest = (from, to) => make((p) => { assert.equal(MANIFEST.split(from).length, 2, from); p.around['AppxManifest.xml'] = MANIFEST.replace(from, () => to); });

test('a package with the app, the three packages it runs and the right switches passes', () => {
  assert.deepEqual(make(), []);
});

test('a file that does not belong in the package, or is not what it was built from, is named', () => {
  const extra = (name) => make((p) => { p.inside[name] = 'x'; });
  for (const name of ['test/net.test.mjs', 'assets/mohur.svg', 'src/main.mjs.map', 'src/.env', 'node_modules/zod/index.js', 'node_modules/node-gyp-build/bin.js',
    'node_modules/@signalapp/libsignal-client/dist/index.d.ts', 'node_modules/@signalapp/libsignal-client/node_modules/type-fest/index.js']) {
    assert.ok(extra(name).includes(`${name} does not belong in the package`), name);
  }
  // A name that may be there, but is not in the app's own folder.
  assert.deepEqual(extra('src/core/added.mjs'), ['src/core/added.mjs is not the file it was built from']);
  assert.deepEqual(make((p) => { p.inside['src/core/net.mjs'] = 'other'; }), ['src/core/net.mjs is not the file it was built from']);
  assert.deepEqual(make((p) => { p.outside[LIBRARY] = 'other library'; }), [`${LIBRARY} is not the file it was built from`]);
  assert.deepEqual(make((p) => { p.beside['default_app.asar'] = 'x'; }), ['resources/default_app.asar does not belong in the package']);
  assert.deepEqual(make((p) => { p.beside['app/package.json'] = 'x'; }), ['resources/app/package.json does not belong in the package']);
  const testing = `${WIN32}/testing/prebuilds/win32-x64/@signalapp+libsignal-client.node`;
  assert.ok(make((p) => { p.outside[testing] = 'x'; }).includes(`${testing} does not belong in the package`));
});

test('Electron’s files are in the package as they came, and every one of them', () => {
  assert.deepEqual(make((p) => { p.theirs['other.node'] = 'x'; }), ['other.node is not Electron\'s file']);
  assert.deepEqual(make((p) => { p.theirs['ffmpeg.dll'] = 'changed'; }), ['ffmpeg.dll is not Electron\'s file']);
  assert.deepEqual(make((p) => { p.theirs['Mohur_wer.dll'] = 'changed'; }), ['Mohur_wer.dll is not Electron\'s file']);
  assert.deepEqual(make((p) => { delete p.theirs['ffmpeg.dll']; }), ['Electron\'s ffmpeg.dll is missing']);
  assert.deepEqual(make((p) => { delete p.theirs['LICENSE.electron.txt']; }), ['Electron\'s LICENSE is missing']);
});

test('around the app are its pictures and Windows’ own files, and no other', () => {
  assert.deepEqual(make((p) => { p.around['other.exe'] = 'x'; }), ['other.exe does not belong in the package']);
  assert.deepEqual(make((p) => { p.around['assets/more.png'] = 'x'; }), ['assets/more.png is not the file it was built from']);
  assert.deepEqual(make((p) => { p.around['assets/StoreLogo.scale-100.png'] = 'x'; }), ['assets/StoreLogo.scale-100.png is not the file it was built from']);
  for (const name of ['assets/StoreLogo.scale-100.png', 'resources.pri', 'AppxManifest.xml']) assert.deepEqual(make((p) => { delete p.around[name]; }), [`${name} is missing`]);
});

test('the package asks Windows for what it needs and nothing else', () => {
  const right = '<rescap:Capability Name="runFullTrust"/>';
  const wrong = ['the package must ask Windows for runFullTrust and nothing else'];
  for (const more of ['<Capability Name="internetClient"/>', '<uap:Capability Name="documentsLibrary" />', '<DeviceCapability Name="webcam"/>', '<rescap:Capability\n Name="allowElevation"/>', '<my-own.x:Capability Name="allowElevation"/>']) {
    assert.deepEqual(manifest(right, right + more), wrong, more);
  }
  assert.deepEqual(manifest(right, ''), wrong);
  assert.deepEqual(manifest('    </Application>', '<Extensions><desktop:Extension Category="windows.startupTask"/></Extensions></Application>'), ['the package must add nothing to Windows']);
  const start = ['the package must start Mohur.exe and nothing else'];
  assert.deepEqual(manifest('app\\Mohur.exe', 'app\\other.exe'), start);
  assert.deepEqual(manifest('  </Applications>', '<Application Id="B" Executable="b.exe"></Application></Applications>'), start);
  assert.deepEqual(manifest('0.2.0.0', '0.1.0.0'), ['the package does not have the app\'s version, 0.2.0']);
});

test('nothing in the manifest hides an element from the check, or shows it one that Windows does not see', () => {
  const wrong = 'the manifest must hold no comment but the builder’s own', more = '<rescap:Capability Name="allowElevation"/>';
  const end = '</Capabilities>', asks = 'the package must ask Windows for runFullTrust and nothing else';
  // Windows reads what stands between two CDATA sections; a check that takes
  // comments out first does not.
  assert.deepEqual(manifest(end, `<![CDATA[<!--]]>${more}<![CDATA[-->]]>${end}`), [wrong, asks]);
  const right = '<rescap:Capability Name="runFullTrust"/>';
  assert.deepEqual(manifest(right, `<!-- ${right} -->`), [wrong]);
  assert.deepEqual(manifest(right, `<my-own.x:Capability Name="allowElevation"/><!-- ${right} -->`), [wrong, asks]);
  assert.deepEqual(manifest(end, `<!---->${end}`), [wrong]);
  assert.deepEqual(manifest('<Package ', '<!DOCTYPE Package [<!ENTITY a "b">]><Package '), [wrong]);
  assert.deepEqual(manifest('<!--suppress XmlUnusedNamespaceDeclaration -->', ''), []);
});

test('a file that is missing is named', () => {
  for (const name of ['src/preload.cjs', 'src/renderer/index.html', 'node_modules/@signalapp/libsignal-client/dist/zkgroup/a.js', `${WIN32}/index.js`]) {
    assert.deepEqual(make((p) => { delete p.inside[name]; }), [`${name} is missing from the package`]);
  }
  assert.deepEqual(make((p) => { delete p.outside[LIBRARY]; }), [`resources/app.asar.unpacked/${LIBRARY} is missing`, `${LIBRARY} is missing from the package`]);
  for (const [name, from] of Object.entries(pages)) {
    assert.deepEqual(make((p) => { delete p.beside[name]; }), [`resources/${name} is missing`]);
    assert.deepEqual(make((p) => { p.beside[name] += ' '; }), [`resources/${name} is not ${from}`]);
  }
});

test('what loads the library lies inside app.asar, and every file there has its hash', () => {
  const name = `${WIN32}/index.js`;
  const out = make((p) => { delete p.inside[name]; p.outside[name] = 'load'; });
  assert.deepEqual(out, [`resources/app.asar.unpacked/${name} does not belong in the package`, `${name} must be a file inside app.asar`]);
  const wrong = ['src/main.mjs does not have the hash that app.asar gives it'];
  assert.deepEqual(make((p) => { p.entry = (f, e) => { if (f === 'src/main.mjs') delete e.integrity; }; }), wrong);
  assert.deepEqual(make((p) => { p.entry = (f, e) => { if (f === 'src/main.mjs') e.integrity.hash = sha256('x'); }; }), wrong);
  assert.deepEqual(make((p) => { p.exeHash = () => sha256('x'); }), ['Mohur.exe does not hold the hash of app.asar']);
});

test('each of Electron’s switches must be as Mohur wants it, and an unknown one is not let through', () => {
  const good = '000011001';
  for (let i = 0; i < good.length; i++) {
    const other = good.slice(0, i) + (good[i] === '1' ? '0' : '1') + good.slice(i + 1);
    const wrong = make((p) => { p.fuses = other; });
    assert.equal(wrong.length, 1, other);
    assert.match(wrong[0], good[i] === '1' ? /must be on$/ : /must be off$/);
  }
  assert.deepEqual(make((p) => { p.fuses = good + '0'; }), ['Electron has 10 switches, and this check knows 9']);
  assert.match(make((p) => { p.fuses = 'r' + good.slice(1); })[0], /plain Node" must be off/);
  const unreadable = ['Electron’s switches cannot be read in Mohur.exe'];
  assert.deepEqual(make((p) => { p.sentinels = 0; }), unreadable);
  assert.deepEqual(make((p) => { p.sentinels = 2; }), unreadable);
  assert.deepEqual(make((p) => { p.version = 2; }), unreadable);
});
