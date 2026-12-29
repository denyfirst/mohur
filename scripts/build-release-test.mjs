// Holds build-release.yml to what makes its build worth a signature (C142):
//
//   - the tests, and the tools and other people's code they run, are in a job
//     that can only read, and the build waits for it;
//   - one job can write, the one that stages the draft, and of the tag it runs
//     the build script alone, in a step that holds no token;
//   - no job is let pass after a failure, and none runs an action.
//
// What that script starts is held by release-build-test.ps1: go env and go
// build, which run nothing they compiled.
//
//   node scripts/build-release-test.mjs
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

const workflows = resolve(import.meta.dirname, '..', '.github', 'workflows');
const read = (file) => readFileSync(join(workflows, file), 'utf8').replaceAll('\r\n', '\n').split('\n').filter((line) => !/^\s*(#|$)/.test(line)).join('\n') + '\n';
const text = read('build-release.yml');
const [head, body] = text.split('\njobs:\n');

// parts cuts text at each line that open finds, by what it finds there.
function parts(from, open) {
  const at = [...from.matchAll(open)];
  return at.map((m, i) => [m[1], from.slice(m.index + m[0].length, at[i + 1]?.index)]);
}
const jobs = Object.fromEntries(parts(body, /^ {2}(\S+):$/gm));
const steps = (job) => parts(jobs[job], /^ {6}- (.*)$/gm).map(([first, rest]) => `${first}${rest}`.trimEnd());
// can gives what a job's token may do; a job that does not say it may do what
// the whole workflow may.
const can = (job) => {
  const m = /^ {4}permissions:(.*)\n((?: {6}\S.*\n)*)/m.exec(jobs[job]);
  assert.ok(m, `${job} does not say what it may do`);
  return `${m[1]}${m[2]}`.trim().split(/\n\s*/).join(', ');
};

assert.match(head, /^permissions: \{\}$/m, 'the workflow gives its jobs more than nothing');
assert.deepEqual(Object.keys(jobs), ['tag', 'ready', 'test', 'build'], 'the jobs are others');
assert.deepEqual(Object.keys(jobs).map(can), ['{}', 'actions: read, contents: read, pull-requests: read', 'contents: read', 'contents: write'], 'what the jobs may do');
assert.deepEqual(Object.keys(jobs).map((job) => /^ {4}needs: (.*)$/m.exec(jobs[job])?.[1]), [undefined, 'tag', 'tag', '[tag, ready, test]'], 'what the jobs wait for');
assert.doesNotMatch(text, /^\s*(- )?(if|continue-on-error|uses|container|services|defaults):/m, 'a job passes over a failure, or runs something of others');
// A token goes to a step by name, and each that gets one is looked at here.
assert.equal(text.split('github.token').length - 1, 5, 'another step holds a token');
assert.doesNotMatch(text, /secrets\./, 'a step holds a secret');

const [checkout, tests, ...more] = steps('test');
assert.equal(more.length, 0, 'the tests have another step');
const vuln = /go install (golang\.org\/x\/vuln\/cmd\/govulncheck@v\S+)$/m.exec(read('ci.yml'))[1];
assert.equal(tests, `name: Refuse a release that fails its tests or has a known vulnerability
        run: |
          set -eu
          GOTOOLCHAIN="go$(sed -n 's/^go //p' go.mod)"
          export GOTOOLCHAIN
          go vet ./...
          go test -count=1 -timeout=10m ./...
          GOBIN="\${RUNNER_TEMP}/mohur-tools" go install ${vuln}
          "\${RUNNER_TEMP}/mohur-tools/govulncheck" ./cmd/... ./internal/... ./web/...`, 'the tests of a release');

const [source, build, stage, ...rest] = steps('build');
assert.equal(rest.length, 0, 'the build has another step');
assert.equal(source, checkout, 'the build and the tests check out the tag in two ways');
assert.equal(steps('ready')[0], checkout);
assert.equal(build, `name: Build
        shell: pwsh
        run: ./scripts/release-build.ps1 -Version $env:TAG -Workflow $env:GITHUB_RUN_ID`, 'the step that builds');
// The two steps that hold the token start git, gh and what the shell has, by
// the first word of each line; a line after a backslash goes on with one.
for (const step of [source, stage]) {
  const lines = step.slice(step.indexOf('run: |\n') + 7).replaceAll(/ \\\n\s+/g, ' ').split('\n').map((line) => line.trim());
  for (const line of lines) assert.match(line, /^(set|case|esac|if|then|else|fi|exit|echo|printf|cat|unset|git|gh|'' \| |;;|auth="\$\(printf )/, `a step with the token runs: ${line}`);
  assert.doesNotMatch(lines.join('\n'), /[^|]\|\| |&&|scripts\/(?!release\.ps1)|\bgo (run|test|generate|install|build|vet)\b/, 'a step with the token runs more');
}
console.log('The release is built apart from its tests, by a job that runs nothing it built.');
