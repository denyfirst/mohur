// Holds a built Windows package against what it may carry and how it must be
// set. build.ps1 runs it on every build, and it needs none of the build tools:
//   node check-package.mjs <unpacked .appx> <source it was built from>
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const LIBRARY = 'node_modules/@signalapp/libsignal-client-win32/prebuilds/win32-x64/@signalapp+libsignal-client.node';

// The third-party packages that ship in the app.
export const PACKAGES = ['@signalapp/libsignal-client', '@signalapp/libsignal-client-win32', 'node-gyp-build'];

// What app.asar holds: the app's own files, and of those packages what runs.
const INSIDE = [
  /^package\.json$/,
  /^src\/([a-z-]+\/)*[a-z-]+\.(mjs|cjs|html|css|woff2)$/,
  /^assets\/[a-z0-9-]+\.png$/,
  /^node_modules\/@signalapp\/libsignal-client\/(package\.json|zkgroup\.js|dist\/([\w.-]+\/)*[\w.-]+\.js)$/,
  /^node_modules\/@signalapp\/libsignal-client-win32\/(package\.json|index\.js)$/,
  /^node_modules\/node-gyp-build\/(package\.json|index\.js|node-gyp-build\.js|LICENSE|SECURITY\.md)$/,
];

// What the package holds besides the app in app/, and the pictures in assets/.
const AROUND = ['AppxBlockMap.xml', 'AppxManifest.xml', '[Content_Types].xml', 'resources.pri', 'resources.scale-200.pri'];

// The one comment the builder writes into the manifest. Another, a CDATA section
// or a DOCTYPE could keep an element out of this check's sight, or show it one
// that Windows does not see.
const COMMENT = '<!--suppress XmlUnusedNamespaceDeclaration -->';

// Electron's files that the builder gives another name.
const RENAMED = { 'LICENSE.electron.txt': 'LICENSE', 'Mohur_wer.dll': 'electron_wer.dll' };

// What lies beside app.asar to be read by people, and the file each is: the
// licences, and the pages the app shows.
const READ = {
  'licenses/LICENSE': 'LICENSE',
  'licenses/README.md': 'docs/third-party/README.md',
  'licenses/electron-LICENSE.txt': 'docs/third-party/electron-LICENSE.txt',
  'licenses/libsignal-acknowledgments.md': 'client/node_modules/@signalapp/libsignal-client/dist/acknowledgments.md',
  'licenses/node-gyp-build-LICENSE.txt': 'docs/third-party/node-gyp-build-LICENSE.txt',
  'licenses/schibsted-grotesk-LICENSE.txt': 'docs/third-party/schibsted-grotesk-LICENSE.txt',
  'policies/privacy.md': 'docs/policies/privacy.md',
  'policies/terms.md': 'docs/policies/terms.md',
};
const BESIDE = ['app.asar', `app.asar.unpacked/${LIBRARY}`, ...Object.keys(READ)];

// Electron's switches in Mohur.exe, in their order: 1 is on, 0 is off. An
// Electron with another switch does not pass until someone has looked at it.
const FUSES = [
  ['runs as plain Node', '0'],
  ['encrypts cookies, of which there are none', '0'],
  ['takes NODE_OPTIONS and NODE_EXTRA_CA_CERTS', '0'],
  ['takes --inspect', '0'],
  ['checks the files in app.asar', '1'],
  ['runs app.asar only', '1'],
  ['has a V8 snapshot of its own', '0'],
  ['gives file: pages more rights', '0'],
  ['guards WebAssembly memory with trap handlers', '1'],
];
const SENTINEL = 'dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX';

const sha256 = (data) => crypto.createHash('sha256').update(data).digest('hex');

function filesUnder(dir, below = '') {
  return fs.readdirSync(path.join(dir, below), { withFileTypes: true }).flatMap((e) => {
    const name = below + e.name;
    return e.isDirectory() ? filesUnder(dir, name + '/') : [name];
  }).sort();
}

// readAsar gives the hash of the archive's list, and each file's name with its
// entry in that list and, unless it lies outside, its bytes.
function readAsar(file) {
  const all = fs.readFileSync(file);
  const list = all.subarray(16, 16 + all.readUInt32LE(12));
  const start = 8 + all.readUInt32LE(4);
  const files = new Map();
  const walk = (dir, below) => {
    for (const [name, e] of Object.entries(dir.files)) {
      if (e.files) walk(e, below + name + '/');
      else files.set(below + name, { ...e, data: e.unpacked || e.link ? null : all.subarray(start + Number(e.offset), start + Number(e.offset) + e.size) });
    }
  };
  walk(JSON.parse(list.toString('utf8')), '');
  return { hash: sha256(list), files };
}

const same = (a, b) => fs.existsSync(b) && fs.readFileSync(a).equals(fs.readFileSync(b));

// around lists what is wrong with the package in dir outside app/, and with
// what it asks of Windows.
function around(dir, source) {
  const wrong = [];
  const art = path.join(source, 'packaging', 'windows', 'build', 'appx');
  const files = filesUnder(dir).filter((f) => !f.startsWith('app/'));
  for (const f of files) {
    if (f.startsWith('assets/')) {
      if (!same(path.join(dir, f), path.join(art, f.slice(7)))) wrong.push(`${f} is not the file it was built from`);
    } else if (!AROUND.includes(f)) wrong.push(`${f} does not belong in the package`);
  }
  for (const f of [...AROUND, ...filesUnder(art).map((f) => 'assets/' + f)]) if (!files.includes(f)) wrong.push(`${f} is missing`);
  if (!files.includes('AppxManifest.xml')) return wrong;
  const manifest = fs.readFileSync(path.join(dir, 'AppxManifest.xml'), 'utf8');
  if (manifest.split('<!').length !== manifest.split(COMMENT).length) wrong.push('the manifest must hold no comment but the builder’s own');
  const all = (tag) => [...manifest.matchAll(new RegExp(`<(?:[^\\s<>/:]+:)?${tag}\\b[^>]*>`, 'g'))].map((m) => m[0]);
  const { version } = JSON.parse(fs.readFileSync(path.join(source, 'client', 'package.json'), 'utf8'));
  if (!all('Identity').join().includes(` Version="${version}.0"`)) wrong.push(`the package does not have the app's version, ${version}`);
  if (all('(?:\\w*Capability)').join() !== '<rescap:Capability Name="runFullTrust"/>') wrong.push('the package must ask Windows for runFullTrust and nothing else');
  if (all('Extension').length) wrong.push('the package must add nothing to Windows');
  if (all('Application').join() !== '<Application Id="Mohur" Executable="app\\Mohur.exe" EntryPoint="Windows.FullTrustApplication">') wrong.push('the package must start Mohur.exe and nothing else');
  return wrong;
}

// problems lists what is wrong with the package unpacked in payload, built
// from the source tree in source.
export function problems(payload, source) {
  const wrong = around(payload, source);
  const dir = path.join(payload, 'app');
  const client = path.join(source, 'client');
  // Electron's own files are in it as they are, and all of them.
  const electron = path.join(client, 'node_modules', 'electron', 'dist');
  const theirs = filesUnder(electron).filter((f) => f !== 'electron.exe' && (!f.startsWith('locales/') || f === 'locales/en-US.pak'));
  const ours = filesUnder(dir).filter((f) => f !== 'Mohur.exe' && !f.startsWith('resources/'));
  for (const f of ours) if (!same(path.join(dir, f), path.join(electron, RENAMED[f] ?? f))) wrong.push(`${f} is not Electron's file`);
  const named = ours.map((f) => RENAMED[f] ?? f);
  for (const f of theirs) if (!named.includes(f)) wrong.push(`Electron's ${f} is missing`);

  const resources = path.join(dir, 'resources');
  const beside = filesUnder(resources);
  for (const f of beside) if (!BESIDE.includes(f)) wrong.push(`resources/${f} does not belong in the package`);
  for (const f of BESIDE) if (!beside.includes(f)) wrong.push(`resources/${f} is missing`);
  for (const [f, from] of Object.entries(READ)) if (beside.includes(f) && !same(path.join(resources, f), path.join(source, from))) wrong.push(`resources/${f} is not ${from}`);
  if (!beside.includes('app.asar')) return wrong;

  const { hash, files } = readAsar(path.join(resources, 'app.asar'));
  for (const [name, f] of files) {
    if (name === LIBRARY) {
      if (!f.unpacked) wrong.push(`${name} must lie outside app.asar`);
      continue;
    }
    if (!INSIDE.some((r) => r.test(name))) wrong.push(`${name} does not belong in the package`);
    if (!f.data) {
      wrong.push(`${name} must be a file inside app.asar`);
      continue;
    }
    if (f.integrity?.algorithm !== 'SHA256' || f.integrity.hash !== sha256(f.data)) wrong.push(`${name} does not have the hash that app.asar gives it`);
    // The builder shortens each package.json; every other file goes in as it is.
    if (name.endsWith('package.json')) continue;
    const from = path.join(client, name);
    if (!fs.existsSync(from) || !fs.readFileSync(from).equals(f.data)) wrong.push(`${name} is not the file it was built from`);
  }
  const wanted = ['package.json', ...['src', 'assets', ...PACKAGES.map((name) => `node_modules/${name}`)]
    .flatMap((d) => filesUnder(client, d + '/'))].filter((name) => INSIDE.some((r) => r.test(name)));
  for (const name of [...wanted, LIBRARY]) if (!files.has(name)) wrong.push(`${name} is missing from the package`);
  const library = `app.asar.unpacked/${LIBRARY}`;
  if (beside.includes(library) && !fs.readFileSync(path.join(resources, library)).equals(fs.readFileSync(path.join(client, LIBRARY)))) wrong.push(`${LIBRARY} is not the file it was built from`);

  const exe = fs.readFileSync(path.join(dir, 'Mohur.exe'));
  if (!exe.includes(`"file":"resources\\\\app.asar","alg":"SHA256","value":"${hash}"`)) wrong.push('Mohur.exe does not hold the hash of app.asar');
  const at = exe.indexOf(SENTINEL) + SENTINEL.length;
  if (at < SENTINEL.length || exe.indexOf(SENTINEL, at) >= 0 || exe[at] !== 1) {
    wrong.push('Electron’s switches cannot be read in Mohur.exe');
  } else {
    const set = exe.subarray(at + 2, at + 2 + exe[at + 1]).toString('latin1');
    if (set.length !== FUSES.length) wrong.push(`Electron has ${set.length} switches, and this check knows ${FUSES.length}`);
    FUSES.forEach(([what, want], i) => { if (set[i] !== want) wrong.push(`the switch "${what}" must be ${want === '1' ? 'on' : 'off'}`); });
  }
  return wrong;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const wrong = problems(process.argv[2], process.argv[3]);
  for (const w of wrong) console.error(w);
  if (wrong.length) process.exit(1);
  console.log('the package holds what it should, and nothing else');
}
