// Shows that check.ps1 stops for each thing it says it checks, with that as
// the reason, and that CI runs it: what no job runs would guard nothing. Each
// fault is written into a copy of what is checked in, one at a time.
//
//   node scripts/check-test.mjs base       needs Go and Node as check.ps1 does
//   node scripts/check-test.mjs app        and the app's packages
//   node scripts/check-test.mjs analysis   and the four analysis tools
//
// Not shown: govulncheck and npm audit finding something, as a package with a
// known weakness would have to be fetched for it. What shows here is that
// their word counts.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const root = path.resolve(import.meta.dirname, '..');
const windows = process.platform === 'win32';
const ci = '.github/workflows/ci.yml';

// swap is a fault: in this file, this text becomes that one.
const swap = (file, from, to) => (dir) => {
  const at = path.join(dir, file);
  const text = fs.readFileSync(at, 'utf8');
  assert.equal(text.split(from).length, 2, `${file} holds "${from}" once`);
  fs.writeFileSync(at, text.replace(from, () => to));
};
const add = (file, text) => (dir) => fs.writeFileSync(path.join(dir, file), text);
// refusing is a program of this name, found first, that only fails.
const refusing = (name) => (dir) => {
  const at = path.join(dir, '.work', 'refusing');
  fs.mkdirSync(at, { recursive: true });
  fs.writeFileSync(path.join(at, name), '#!/bin/sh\nexit 1\n', { mode: 0o755 });
  fs.writeFileSync(path.join(at, `${name}.cmd`), '@exit /b 1\r\n');
  return { PATH: at + path.delimiter + process.env.PATH };
};

// onlyTest leaves this one test of the app, or none: all of them take a minute.
const onlyTest = (dir, kept) => {
  const at = path.join(dir, 'client', 'test');
  for (const name of fs.readdirSync(at)) if (name.endsWith('.test.mjs') && name !== kept) fs.rmSync(path.join(at, name));
};

const faults = {
  base: [
    ['a Go that go.mod does not name', swap('go.mod', '\ngo 1.27.5\n', '\ngo 1.27.4\n'), 'this is go1.27.5, and go.mod names go1.27.4'],
    ['a Node that CI does not install', (dir) => {
      const text = fs.readFileSync(path.join(dir, ci), 'utf8');
      fs.writeFileSync(path.join(dir, ci), text.replaceAll('node-v26.15.1-', 'node-v26.15.0-'));
    }, 'and CI has v26.15.0'],
    ['two versions of Node', swap(ci, '/node-v26.15.1-win-x64.zip', '/node-v26.15.0-win-x64.zip'), 'ci.yml names 2 versions of Node'],
    ['a Go file out of form', add('internal/store/form.go', 'package store\n\n  var form = 1\n'), 'gofmt would change: internal'],
    ['a page script that does not parse', add('client/src/renderer/half.mjs', 'export const half = {\n'), 'reading client/src/renderer/half.mjs failed'],
    ['an admin page script that does not parse', add('web/half.mjs', 'export const half = {\n'), 'reading web/half.mjs failed'],
    ['a pinned version nobody looks at', swap('client/package.json', '"electron": "45.8.3"', '"electron": "^45.8.3"'), 'reading the pinned versions failed'],
    ['a release job that can write and runs the tests', swap('.github/workflows/build-release.yml', '    permissions:\n      contents: write\n    steps:\n', '    permissions:\n      contents: write\n    steps:\n      - run: go test ./...\n'), 'reading the release workflow failed'],
    ['a go.mod that go mod tidy would change', swap('go.mod', 'golang.org/x/text v0.45.0 // indirect', 'golang.org/x/text v0.45.0'), 'go mod tidy: go.mod or go.sum is not as it leaves them'],
    ['a package that is linked and must not be', (dir) => {
      fs.appendFileSync(path.join(dir, 'go.mod'), '\nrequire golang.org/x/crypto/openpgp v0.1.0\n\nreplace golang.org/x/crypto/openpgp => ./pgp\n');
      fs.mkdirSync(path.join(dir, 'pgp'));
      add('pgp/go.mod', 'module golang.org/x/crypto/openpgp\n')(dir);
      add('pgp/pgp.go', 'package openpgp\n')(dir);
      add('internal/store/pgp_test.go', 'package store\n\nimport _ "golang.org/x/crypto/openpgp"\n')(dir);
    }, 'the unmaintained OpenPGP package is linked'],
    ['what vet finds in code for Linux alone', add('internal/store/fault_linux.go', 'package store\n\nimport "fmt"\n\nfunc fault() { fmt.Printf("%d", "x") }\n'), 'go vet for linux failed'],
    ['what does not compile on a Mac alone', add('internal/store/fault_darwin.go', 'package store\n\nvar fault int = "x"\n'), 'go vet for darwin failed'],
    ['what does not compile on Windows alone', add('internal/store/fault_windows.go', 'package store\n\nvar fault int = "x"\n'), 'go vet for windows failed'],
  ],
  app: [
    ['a word against a package of the app', refusing('npm'), 'npm audit failed'],
    ['a test of the app that fails', (dir) => {
      onlyTest(dir, '');
      add('client/test/fault.test.mjs', "import { test } from 'node:test';\ntest('fault', () => { throw new Error('planted'); });\n")(dir);
    }, 'a test of the app failed'],
    // A page that no test opened must not look tested.
    ['a machine without a browser for the pages', (dir) => {
      onlyTest(dir, 'window-page.test.mjs');
      return { MOHUR_BROWSER: path.join(dir, 'no-browser') };
    }, 'a test of the app failed'],
  ],
  analysis: [
    ['another version of a tool', swap(ci, 'cmd/gosec@v2.31.0', 'cmd/gosec@v2.30.0'), 'gosec is v2.31.0, and CI has v2.30.0: go install'],
    ['a tool CI no longer installs', swap(ci, '          go install golang.org/x/vuln/cmd/govulncheck@v1.9.0\n', ''), 'ci.yml installs other tools: actionlint gosec staticcheck'],
    ['a workflow with a mistake', swap(ci, '    name: Static and vulnerability analysis\n', '    name: Static and vulnerability analysis\n    nosuchkey: 1\n'), 'actionlint failed'],
    ['what staticcheck finds in code for Linux alone', add('internal/store/fault_linux.go', 'package store\n\nfunc neverCalled() {}\n'), 'staticcheck for linux failed'],
    ['what gosec finds in code for Linux alone', add('internal/store/fault_linux.go', 'package store\n\nimport "os"\n\n// Fault is planted.\nfunc Fault() error { return os.Chmod("x", 0o777) }\n'), 'gosec for linux failed'],
    ['a list of known weaknesses that gives no answer', () => ({ HTTPS_PROXY: 'http://127.0.0.1:9' }), 'govulncheck for linux failed'],
    ['what staticcheck finds in code for Windows alone', add('internal/store/fault_windows.go', 'package store\n\nfunc neverCalled() {}\n'), 'staticcheck for windows failed'],
  ],
};

const part = process.argv[2];
assert.ok(Object.hasOwn(faults, part) && process.argv.length === 3, 'say base, app or analysis');

// Each part is run by CI as it is run here. The tests are the exception: only
// CI has the race detector everywhere.
const jobs = fs.readFileSync(path.join(root, ci), 'utf8');
for (const name of Object.keys(faults)) assert.ok(jobs.includes(`\n          ./scripts/check.ps1 -Only ${name}\n`), `no job of CI runs the part ${name}`);
assert.ok(jobs.includes('\n          go test -race -shuffle=on -count=1 -timeout=10m ./...\n'), 'no job of CI runs the Go tests');

const work = fs.mkdtempSync(path.join(os.tmpdir(), 'mohur-check-'));
// The Go that go.mod names, also where a fault names another.
const go = `go${/^go (\S+)$/m.exec(fs.readFileSync(path.join(root, 'go.mod'), 'utf8'))[1]}`;
const git = (dir, ...args) => execFileSync('git', ['-C', dir, ...args], { encoding: 'utf8' });

// run copies what is checked in, or would be, writes the fault, and gives back
// what check.ps1 said and whether it passed.
async function run(name, fault) {
  const dir = path.join(work, name);
  fs.mkdirSync(dir);
  git(dir, 'init', '-q');
  for (const file of git(root, 'ls-files', '--cached', '--others', '--exclude-standard').trim().split('\n')) {
    if (!fs.existsSync(path.join(root, file))) continue;
    fs.mkdirSync(path.dirname(path.join(dir, file)), { recursive: true });
    fs.copyFileSync(path.join(root, file), path.join(dir, file));
  }
  git(dir, 'add', '-A');
  const packages = path.join(root, 'client', 'node_modules');
  if (part === 'app') fs.symlinkSync(fs.realpathSync(packages), path.join(dir, 'client', 'node_modules'), 'junction');
  const more = fault(dir);
  const shell = windows ? ['powershell.exe', '-NoProfile', '-ExecutionPolicy', 'Bypass'] : ['pwsh', '-NoProfile'];
  const child = spawn(shell[0], [...shell.slice(1), '-File', path.join(dir, 'scripts', 'check.ps1'), '-Only', part],
    { cwd: dir, env: { ...process.env, GOTOOLCHAIN: go, NO_COLOR: '1', ...more }, stdio: ['ignore', 'pipe', 'pipe'] });
  let said = '';
  for (const from of [child.stdout, child.stderr]) from.setEncoding('utf8').on('data', (text) => { said += text; });
  const code = await new Promise((done) => { child.on('close', done); });
  // PowerShell breaks a long message into lines, with marks of its own.
  return { code, said: said.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, '').replace(/\r?\n\s*(\|\s*)?/g, ' ') };
}

let wrong = 0;
const left = faults[part].map((one, i) => [...one, `f${i}`]);
async function worker() {
  for (let one; (one = left.shift());) {
    const [what, fault, words, name] = one;
    const { code, said } = await run(name, fault);
    if (code !== 0 && said.includes(words) && !said.includes(`${part}: passed`)) { console.log(`ok    ${what}`); continue; }
    console.log(`WRONG ${what}: exit ${code}: ${said.slice(-1500)}`);
    wrong++;
  }
}
try {
  await Promise.all(Array.from({ length: 4 }, worker));
} finally {
  // The link to the packages goes first, so that nothing follows it.
  for (const name of fs.readdirSync(work)) fs.rmSync(path.join(work, name, 'client', 'node_modules'), { force: true, recursive: false });
  fs.rmSync(work, { recursive: true, force: true });
}
console.log(wrong ? `${wrong} of ${faults[part].length} faults are wrong.` : `All ${faults[part].length} faults stop it.`);
process.exitCode = wrong ? 1 : 0;
