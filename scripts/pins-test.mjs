// Runs pins.mjs and pins-issue.mjs against answers of its own, and holds
// pinned-versions.yml to what they need. Nothing here reaches a network.
//
//   node scripts/pins-test.mjs
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { newer, readHeld, readPins, repository, run } from './pins.mjs';
import { keep, title } from './pins-issue.mjs';

// What this repository pins, by name. A pin that is new or gone belongs here,
// so that none leaves the weekly look without somebody saying so.
const real = readPins(repository);
assert.deepEqual(real.map((pin) => pin.name), ['Go', 'go.etcd.io/bbolt', 'golang.org/x/crypto', 'golang.org/x/net',
  'golang.org/x/sys', 'golang.org/x/text', 'govulncheck', 'Node.js', 'staticcheck', 'gosec', 'actionlint',
  '@signalapp/libsignal-client', 'electron', 'zod (override)', 'uuid (override)', 'semver (override)',
  'electron-builder', 'minimatch (override)', 'tar (override)', 'cross-spawn (override)']);
readHeld(repository, real, new Date().toISOString().slice(0, 10));
// Every archive of Node.js that a workflow fetches is held to a hash, and the
// same archive to the same one.
const hashes = new Map();
for (const name of repository.list('.github/workflows')) {
  const text = repository.read(`.github/workflows/${name}`);
  const fetched = [...text.matchAll(/\/(node-v\S+) \\\n\s+--output (\S+)\n\s+printf '%s {2}%s\\n' ([0-9a-f]{64}) \\\n\s+(\S+) \| sha256sum -c -\n/g)];
  assert.equal(fetched.length, text.split('nodejs.org').length - 1, `${name}: an archive without its hash`);
  for (const [, archive, saved, hash, checked] of fetched) {
    assert.equal(saved, checked, `${name}: ${archive}`);
    assert.equal(hashes.get(archive) ?? hash, hash, `${name}: ${archive} has another hash elsewhere`);
    hashes.set(archive, hash);
  }
}
assert.deepEqual([...hashes.keys()].map((one) => one.replace(/^node-v[0-9.]+-/, '')).sort(), ['linux-x64.tar.xz', 'win-x64.zip']);
// And the files that can hold one: another package.json would not be read.
assert.deepEqual(execFileSync('git', ['ls-files', '*go.mod', '*package.json', '*Dockerfile*', '*requirements*.txt'], { encoding: 'utf8' })
  .trim().split('\n'), ['client/package.json', 'go.mod', 'packaging/windows/package.json']);

// Numbers are compared as numbers, one after the other.
for (const [a, b, says] of [
  ['1.2.4', '1.2.3', true], ['1.10.0', '1.9.9', true], ['2.0.0', '1.99.99', true],
  ['1.2.3', '1.2.3', false], ['1.2.3', '1.2.4', false], ['1.9.9', '1.10.0', false], ['1.2.9', '1.3.0', false],
]) assert.equal(newer(a, b), says, `${a} after ${b}`);

// A small repository, and an upstream where everything is current.
const nodeLine = (version, folder = version, system = 'linux-x64.tar.xz') =>
  `            https://nodejs.org/dist/v${folder}/node-v${version}-${system} \\\n`;
const tree = {
  'go.mod': 'module example.test/m\n\ngo 1.27.5\n\nrequire (\n\texample.test/a v1.2.3\n)\n\nrequire example.test/b v0.0.0-20240726163527-a2c0da244d78 // indirect\n',
  '.github/workflows/ci.yml': `      # go install example.test/old/cmd/tool@v0.0.1
          git remote add origin "https://github.com/\${GITHUB_REPOSITORY}.git"
          git -c "http.https://github.com/.extraheader=AUTHORIZATION: basic \${auth}" fetch
          go install example.test/t/v2/cmd/tool@v2.0.0
          go install ./cmd/own
          npm ci --ignore-scripts
${nodeLine('26.13.1')}${nodeLine('26.13.1', '26.13.1', 'win-x64.zip')}`,
  '.github/workflows/release.yml': `          GOBIN="\${RUNNER_TEMP}/tools" go install example.test/t/v2/cmd/tool@v2.0.0\n${nodeLine('26.13.1')}`,
  'client/package.json': JSON.stringify({
    version: '0.2.0',
    dependencies: { '@scope/core': '0.9.0' },
    devDependencies: { shell: '45.4.1' },
    overrides: { '@scope/types': { deep: '4.6.7' }, 'both@>=7.0.0 <7.8.6': '7.8.6' },
  }),
  'packaging/windows/package.json': JSON.stringify({ devDependencies: { packer: '26.18.1' }, overrides: { both: '7.8.6' } }),
  'scripts/pins-held.json': '[]',
};
const files = (changed = {}) => {
  const all = { ...tree, ...changed };
  return {
    read: (path) => all[path] ?? assert.fail(`no file ${path}`),
    list: (path) => Object.keys(all).filter((one) => one.startsWith(`${path}/`)).map((one) => one.slice(path.length + 1)),
  };
};
const has = { '@scope/core': '0.9.0', shell: '45.4.1', deep: '4.6.7', both: '7.8.6', packer: '26.18.1' };
// What a registry says: these versions, each with what is said against it.
const versions = (list, against = {}) => ({
  versions: Object.fromEntries(list.map((one) => [one, against[one] ? { deprecated: against[one] } : {}])),
});
const nodes = (...list) => JSON.stringify(list.map(([version, lts]) => ({ version: `v${version}`, lts })));
const asked = [];
const ask = (changed = {}) => ({
  go: async () => changed.go ?? 'go1.27.5\ntime 2026-12-04T21:51:27Z\n',
  node: async () => changed.node ?? nodes(['27.0.0', false], ['26.13.1', 'Name'], ['24.20.0', 'Older']),
  npm: async (name) => {
    asked.push(name);
    return JSON.stringify({ name, ...versions([has[name]]), ...changed[name] });
  },
  module: async (path, version) => {
    asked.push(`${path}@${version}`);
    return JSON.stringify({ Path: path, Version: version, ...changed[path] });
  },
});
const look = async (changedFiles, changedAnswers, today = '2026-12-24') => {
  const lines = [];
  const errors = [];
  const code = await run({
    files: files(changedFiles), ask: ask(changedAnswers), today, print: (one) => lines.push(one), complain: (one) => errors.push(one),
  });
  const table = lines.join('\n');
  const state = (name) => table.split('\n').find((row) => row.startsWith(`| \`${name}\` |`))?.split(' | ').slice(3).join(' / ').slice(0, -2);
  return { code, table, state, errors: errors.join('\n') };
};
const update = (version) => ({ Update: { Version: version } });

// Everything current, and every pin asked for once, with its own version.
let seen = await look();
assert.equal(seen.code, 0, seen.errors);
assert.equal(seen.table, `| Pinned | Where | Version | Newest | State |
|---|---|---|---|---|
| \`Go\` | \`go.mod\` | 1.27.5 | 1.27.5 | current |
| \`example.test/a\` | \`go.mod\` | v1.2.3 | v1.2.3 | current |
| \`example.test/b\` | \`go.mod\` | v0.0.0-20240726163527-a2c0da244d78 | v0.0.0-20240726163527-a2c0da244d78 | current |
| \`tool\` | \`.github/workflows/ci.yml\`, \`.github/workflows/release.yml\` | v2.0.0 | v2.0.0 | current |
| \`Node.js\` | \`.github/workflows/ci.yml\`, \`.github/workflows/release.yml\` | 26.13.1 | 26.13.1 | current |
| \`@scope/core\` | \`client/package.json\` | 0.9.0 | 0.9.0 | current |
| \`shell\` | \`client/package.json\` | 45.4.1 | 45.4.1 | current |
| \`deep (override)\` | \`client/package.json\` | 4.6.7 | 4.6.7 | current |
| \`both (override)\` | \`client/package.json\`, \`packaging/windows/package.json\` | 7.8.6 | 7.8.6 | current |
| \`packer\` | \`packaging/windows/package.json\` | 26.18.1 | 26.18.1 | current |`);
assert.deepEqual(asked, ['example.test/a@v1.2.3', 'example.test/b@v0.0.0-20240726163527-a2c0da244d78', 'example.test/t/v2@v2.0.0',
  '@scope/core', 'shell', 'deep', 'both', 'packer']);

// Each kind of pin behind, withdrawn or given up, one at a time.
for (const [answers, name, state] of [
  [{ go: 'go1.28.0\ntime x\n' }, 'Go', '1.28.0 / **behind**'],
  [{ node: nodes(['27.1.0', false], ['24.20.0', 'Older'], ['26.15.1', 'Name'], ['26.13.1', 'Name']) }, 'Node.js', '26.15.1 / **behind**'],
  [{ 'example.test/a': update('v1.2.4') }, 'example.test/a', 'v1.2.4 / **behind**'],
  [{ 'example.test/b': update('v0.1.0') }, 'example.test/b', 'v0.1.0 / **behind**'],
  [{ 'example.test/t/v2': update('v2.1.0') }, 'tool', 'v2.1.0 / **behind**'],
  [{ 'example.test/a': { Retracted: ['do not | use'] } }, 'example.test/a', 'v1.2.3 / **withdrawn by its author**'],
  [{ 'example.test/a': { Deprecated: 'use | b' } }, 'example.test/a', 'v1.2.3 / **given up by its author**'],
  [{ shell: versions(['45.4.1', '45.10.0', '45.9.9', '46.0.0-beta.7']) }, 'shell', '45.10.0 / **behind**'],
  [{ '@scope/core': versions(['0.9.0', '1.0.0']) }, '@scope/core', '1.0.0 / **behind**'],
  [{ both: versions(['7.8.6', '7.9.0', '8.0.0']) }, 'both (override)', '7.9.0 / **behind**'],
  [{ packer: versions(['26.18.0']) }, 'packer', '26.18.0 / **withdrawn by its author**'],
  [{ packer: versions(['26.18.0', '26.18.1'], { '26.18.1': 'broken | build' }) }, 'packer', '26.18.0 / **given up by its author**'],
  [{ deep: versions(['4.6.7'], { '4.6.7': 'x' }) }, 'deep (override)', '4.6.7 / **given up by its author**'],
]) {
  seen = await look({}, answers);
  assert.equal(seen.code, 3, name);
  assert.equal(seen.state(name), state);
  assert.equal(seen.table.match(/\*\*/g).length, 2, 'only that one is behind');
}
// What is no reason to move: a newer major version of an override, a version
// that is still tried out or that its author calls broken, an older one, and a
// Node.js that is not kept for long.
for (const [answers, name, newest] of [
  [{ both: versions(['7.8.6', '8.0.0']) }, 'both (override)', '7.8.6'],
  [{ shell: versions(['45.4.1', '46.0.0-beta.7']) }, 'shell', '45.4.1'],
  [{ shell: versions(['45.4.1', '45.5.0'], { '45.5.0': 'broken' }) }, 'shell', '45.4.1'],
  [{ node: nodes(['27.1.0', false], ['24.20.0', 'Older']) }, 'Node.js', '24.20.0'],
]) {
  seen = await look({}, answers);
  assert.equal(seen.code, 0, name);
  assert.equal(seen.state(name), `${newest} / current`);
}

// A hold keeps one version back from one newer version until its day.
const hold = {
  pin: 'tool', stays: 'v2.0.0', against: 'v2.1.0', decided: '2026-12-24', again: '2027-01-20', reason: 'It stops.',
};
const holding = (changed, ...more) => ({ 'scripts/pins-held.json': JSON.stringify([{ ...hold, ...changed }, ...more]) });
const behind = { 'example.test/t/v2': update('v2.1.0') };
for (const [answers, today, code, state] of [
  [behind, '2026-12-24', 0, 'v2.1.0 / held until 2027-01-20'],
  [behind, '2027-01-19', 0, 'v2.1.0 / held until 2027-01-20'],
  [behind, '2027-01-20', 3, 'v2.1.0 / **behind**'],
  [{ 'example.test/t/v2': update('v2.1.1') }, '2026-12-24', 3, 'v2.1.1 / **behind**'],
  [{ 'example.test/t/v2': { ...update('v2.1.0'), Retracted: ['x'] } }, '2026-12-24', 3, 'v2.1.0 / **withdrawn by its author**, **behind**'],
]) {
  seen = await look(holding({}), answers, today);
  assert.equal(seen.code, code, state);
  assert.equal(seen.state('tool'), state);
}
seen = await look(holding({}), { ...behind, 'example.test/a': update('v2.1.0') });
assert.equal(seen.code, 3, 'a hold is for its own pin alone');

// A hold that says less, or lasts longer, than it may is refused.
for (const [held, why] of [
  [holding({ pin: 'other' }), 'not one version this repository pins'],
  [holding({}, hold), 'not one version this repository pins'],
  [holding({ stays: 'v1.9.0' }), 'it is pinned to v2.0.0 now'],
  [holding({ against: 'v2.0.0' }), 'it names no newer version'],
  [holding({ against: 2 }), 'it names no newer version'],
  [holding({ against: undefined }), 'and nothing else'],
  [holding({ until: 'ever' }), 'and nothing else'],
  [holding({ reason: ' ' }), 'no reason'],
  [holding({ decided: '2026-12-25' }), 'decided is not a day up to today'],
  [holding({ decided: '2026-02-30' }), 'decided is not a day up to today'],
  [holding({ again: '2027-04-04' }), 'within 100 days'],
  [holding({ again: '2026-12-24' }), 'within 100 days'],
  [holding({ again: 'never' }), 'within 100 days'],
  [{ 'scripts/pins-held.json': '{}' }, 'not a list'],
]) {
  seen = await look(held, behind);
  assert.equal(seen.code, 1, why);
  assert.match(seen.errors, new RegExp(why));
  assert.equal(seen.table, '');
}
assert.equal((await look(holding({ again: '2027-04-03' }), behind)).code, 0, 'a hundred days');

// A pin that cannot be read stops the look: nobody would watch it.
const mod = tree['go.mod'];
const ci = '.github/workflows/ci.yml';
const app = 'client/package.json';
const appWith = (changed) => ({ [app]: JSON.stringify({ ...JSON.parse(tree[app]), ...changed }) });
for (const [changed, why] of [
  [{ 'go.mod': mod.replace('go 1.27.5\n', '') }, 'no Go version'],
  [{ 'go.mod': mod.replace('1.27.5', '1.28rc1') }, 'cannot read: go 1.28rc1'],
  [{ 'go.mod': `${mod}\ngo 1.27.4\n` }, 'cannot read: go 1.27.4'],
  [{ 'go.mod': `${mod}\nreplace example.test/a => ../a\n` }, 'cannot read: replace'],
  [{ 'go.mod': `${mod}\ntoolchain go1.27.5\n` }, 'cannot read: toolchain'],
  [{ 'go.mod': `${mod}\nexample.test/c v1.0.0\n` }, 'cannot read: example.test/c'],
  [{ 'go.mod': `${mod}\nexclude example.test/a v1.2.4\n` }, 'cannot read: exclude'],
  [{ 'go.mod': mod.replace('v1.2.3', 'v1.2') }, 'cannot read: example.test/a v1.2'],
  [{ 'go.mod': mod.replace('v1.2.3', 'v1.2.3 v1.2.4') }, 'cannot read: example.test/a v1.2.3 v1.2.4'],
  [{ [ci]: tree[ci].replace('tool@v2.0.0', 'tool@latest') }, 'without a version'],
  [{ [ci]: tree[ci].replace('tool@v2.0.0', 'tool@v2.0.0 && true') }, 'without a version'],
  [{ [ci]: tree[ci].replace('go install example.test/t', 'go run example.test/t') }, 'without a version'],
  [{ [ci]: tree[ci].replace('tool@v2.0.0', 'tool@v2.0.1') }, 'tool is v2.0.1 in .* and v2.0.0 in'],
  [{ [ci]: tree[ci].replace('example.test/t/', 'example.test/u/') }, 'tool is v2.0.0 in'],
  [{ [ci]: `${tree[ci]}      - uses: example/action@v4\n` }, 'without a version'],
  [{ [ci]: `${tree[ci]}          npx packer\n` }, 'without a version'],
  [{ [ci]: `${tree[ci]}          npm install -g packer\n` }, 'without a version'],
  [{ [ci]: `${tree[ci]}          curl -O https://example.test/tool-1.0.0.tar.gz\n` }, 'without a version'],
  [{ [ci]: `${tree[ci]}          curl -O http://nodejs.org/dist/v26.13.1/node-v26.13.1-linux-x64.tar.xz\n` }, 'without a version'],
  [{ [ci]: `${tree[ci]}          curl -O https://github.com/a/b/releases/download/v1/b\n` }, 'without a version'],
  [{ [ci]: tree[ci].replace(nodeLine('26.13.1'), nodeLine('26.13.1', '26.13.0')) }, 'without a version'],
  [{ [ci]: tree[ci].replace(nodeLine('26.13.1'), nodeLine('26.13.0')) }, 'Node.js is 26.13.0 in .* and 26.13.1 in'],
  [{ [ci]: `${tree[ci]}${nodeLine('26.13.0', '26.13.0', 'win-x64.zip')}` }, 'Node.js is 26.13.1 in .* and 26.13.0 in'],
  [{ [ci]: `${tree[ci]}${nodeLine('26.13.1', '26.13.1', 'win-x64.msi')}` }, 'without a version'],
  [appWith({ dependencies: { '@scope/core': '^0.9.0' } }), 'without an exact version: @scope/core'],
  [appWith({ dependencies: { '@scope/core': 'latest' } }), 'without an exact version: @scope/core'],
  [appWith({ devDependencies: { shell: '45.4.1-beta.1' } }), 'without an exact version: shell'],
  [appWith({ optionalDependencies: { other: 'git+https://example.test/x' } }), 'without an exact version: other'],
  [appWith({ dependencies: { '../x': '1.0.0' } }), 'without an exact version: ../x'],
  [appWith({ overrides: { '@scope/types': { deep: '^4.6.7' } } }), 'without an exact version: deep'],
  [appWith({ overrides: { '@scope/types': { '.': '1.0.0' } } }), 'without an exact version: .'],
  [appWith({ overrides: { both: '7.8.7' } }), 'both \\(override\\) is 7.8.7 in .* and 7.8.6 in'],
]) {
  seen = await look(changed);
  assert.equal(seen.code, 1, why);
  assert.match(seen.errors, new RegExp(why));
}

// An answer that did not come, or is not one, is no "current", and what it
// says reaches neither the table nor the issue.
const link = '[x](https://example.test)';
for (const [answers, name] of [
  [{ go: '<html>' }, 'Go'],
  [{ go: 'go1.28rc1\n' }, 'Go'],
  [{ go: `go1.27.5 | ${link}\n` }, 'Go'],
  [{ node: '<html>' }, 'Node.js'],
  [{ node: nodes(['27.1.0', false]) }, 'Node.js'],
  [{ node: nodes([`26.15.1 | ${link}`, 'Name']) }, 'Node.js'],
  [{ 'example.test/a': update(`v1.2.4 | ${link}`) }, 'example.test/a'],
  [{ 'example.test/a': { Update: {} } }, 'example.test/a'],
  [{ 'example.test/a': { Version: 'v9.9.9' } }, 'example.test/a'],
  [{ 'example.test/a': { Path: 'example.test/z' } }, 'example.test/a'],
  [{ shell: { name: 'shall' } }, 'shell'],
  [{ shell: { versions: {} } }, 'shell'],
  [{ shell: { versions: null } }, 'shell'],
  [{ shell: versions([`45.5.0 | ${link}`]) }, 'shell'],
]) {
  seen = await look({}, { ...behind, ...answers });
  assert.equal(seen.code, 1, name);
  assert.equal(seen.state(name), '? / no answer');
  assert.equal(seen.state('tool'), 'v2.1.0 / **behind**', 'the others are still told');
  assert.ok(!seen.table.includes('https'));
}

// The issue. GitHub's part is played here.
const bot = { login: 'github-actions[bot]' };
const report = (await look({}, behind)).table;
const issue = async (action, open, text = report) => {
  const sent = [];
  const said = await keep({
    action,
    report: text,
    call: async (method, path, body) => {
      if (method === 'GET') {
        assert.equal(path, 'issues?state=open&creator=github-actions%5Bbot%5D&per_page=100');
        return open;
      }
      sent.push([method, path, body]);
      return { number: 7 };
    },
  });
  return { said, sent };
};
let kept = await issue('open', []);
assert.equal(kept.said, 'opened issue 7');
const [[, , created]] = kept.sent;
assert.deepEqual(kept.sent, [['POST', 'issues', { title, body: created.body }]]);
assert.ok(created.body.endsWith(`\n\n${report}\n`));
// An npm scope is somebody's name on GitHub, who would be told every time.
assert.ok(!created.body.replace(/`[^`\n]*`/g, '').includes('@'));
const mine = { number: 3, title, user: bot, body: created.body.replaceAll('\n', '\r\n') };
assert.deepEqual((await issue('open', [mine])).sent, [], 'the same list is not said twice');
kept = await issue('open', [{ ...mine, body: 'an older list' }]);
assert.deepEqual(kept.sent, [['PATCH', 'issues/3', { body: created.body }],
  ['POST', 'issues/3/comments', { body: 'The list above has changed.' }]]);
kept = await issue('close', [mine]);
assert.deepEqual(kept.sent, [['POST', 'issues/3/comments', { body: 'Nothing is behind any more.' }],
  ['PATCH', 'issues/3', { state: 'closed' }]]);
assert.deepEqual((await issue('close', [])).sent, []);
for (const other of [{ ...mine, user: { login: 'somebody' } }, { ...mine, title: `${title}!` }, { ...mine, pull_request: {} }]) {
  assert.deepEqual((await issue('close', [other])).sent, [], 'only the issue this job opened is its own');
  assert.equal((await issue('open', [other])).said, 'opened issue 7');
}
await assert.rejects(issue('open', Array(100).fill({ ...mine, title: 'x' })), /more open issues/);
await assert.rejects(issue('open', [], ''), /not a table/);
await assert.rejects(issue('', []), /open or close/);

// The workflow: once a week, and the token only where the issue is written.
const workflow = repository.read('.github/workflows/pinned-versions.yml').replaceAll('\r\n', '\n');
assert.match(workflow, /^ {4}- cron: "\d+ \d+ \* \* [0-6]"$/m);
assert.match(workflow, /^ {2}workflow_dispatch:$/m);
assert.match(workflow, /^permissions: \{\}$/m);
assert.match(workflow, /\n {4}permissions:\n {6}contents: read\n {6}issues: write\n {4}steps:\n/);
assert.doesNotMatch(workflow, /continue-on-error/);
const steps = workflow.split(/\n {6}- name: /).slice(1);
assert.deepEqual(steps.map((step) => /github\.token|secrets\./.test(step)), [false, false, true]);
assert.match(steps[1], /node scripts\/pins\.mjs > "\$\{RUNNER_TEMP\}\/pins\.md" \|\| status=\$\?/);
assert.match(steps[1], /\n {10}0\) echo "issue=close" >> "\$\{GITHUB_OUTPUT\}" ;;\n {10}3\) echo "issue=open" >> "\$\{GITHUB_OUTPUT\}" ;;\n {10}\*\) exit 1 ;;\n/);
assert.match(steps[2], /\n {8}if: github\.ref == 'refs\/heads\/main'\n/);
assert.match(steps[2], /\n {8}run: node scripts\/pins-issue\.mjs "\$\{ISSUE\}" "\$\{RUNNER_TEMP\}\/pins\.md"\n/);

console.log(`Pinned versions: ${real.length} are looked at every week, and what is behind is told in one issue.`);
