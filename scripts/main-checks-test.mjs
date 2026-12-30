// Runs scripts/main-checks.sh, scripts/main-checks-issue.sh and the two
// statements of docs/RELEASING.md that make a tag, the dry run's and the
// release's, against a stand-in for GitHub:
//
//   - green is said only when the newest answer of every check is: not when one
//     failed, was cut off, never ran, is still running, or GitHub is silent at
//     any of the questions;
//   - CodeQL, which has no file here, is one of them, and has to be switched on;
//   - a red one is forgotten once the same job passes, and not because another
//     job of its workflow did, or because it was skipped;
//   - one issue opens, is not repeated, says what changed, and closes; it says
//     nothing of what was found, and a stranger's issue is not taken for it;
//   - a tag is made only on the commit GitHub's main is on, once that commit's
//     own checks are green, whatever main said yesterday; a fault that the new
//     release cures does not hold it up.
//
// It also holds main-checks.yml to the workflows there are.
//
//   node scripts/main-checks-test.mjs [-only <words of a case>]
//
// Windows, which is slow to start the many small programs of a shell script,
// runs the cases with a tag in CI, and Linux all of them.
//
// The gh is the real one, so a wrong question gets a wrong answer. It is told
// that GitHub is github.localhost, which it asks without TLS, and that the way
// there is this test, so nothing reaches a network. PowerShell gets each
// statement on its input, a line at a time, as its window does: Windows
// PowerShell on Windows, where a release is tagged, and pwsh, or what PWSH
// names, elsewhere.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { cpSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { availableParallelism, tmpdir } from 'node:os';
import { join, resolve } from 'node:path';

const here = resolve(import.meta.dirname, '..');
const read = (path) => readFileSync(join(here, path), 'utf8').replaceAll('\r\n', '\n');
const only = process.argv[2] === '-only' ? process.argv[3] : '';
const tmp = mkdtempSync(join(tmpdir(), 'mohur-checks-'));
process.on('exit', () => rmSync(tmp, { recursive: true, force: true, maxRetries: 5 }));

const files = readdirSync(join(here, '.github/workflows'));
const nameOf = (file) => /^name: (.+)$/m.exec(read(`.github/workflows/${file}`))[1];
const scheduled = files.filter((file) => /^ {2}schedule:$/m.test(read(`.github/workflows/${file}`)));
const script = read('scripts/main-checks.sh');
const repository = /^repo=\$\{GITHUB_REPOSITORY:-(.+)\}$/m.exec(script)[1];
const outside = /^outside='(.*)'$/m.exec(script)[1].split(' ');
const title = /^title='(.*)'$/m.exec(read('scripts/main-checks-issue.sh'))[1];
const bot = 'github-actions[bot]';

// A checkout with this repository's workflows and scripts, and a signing key.
const plain = join(tmp, 'plain');
for (const path of ['.github/workflows', 'scripts/main-checks.sh', 'scripts/main-checks-issue.sh']) {
  cpSync(join(here, path), join(plain, path), { recursive: true });
}
writeFileSync(join(tmp, 'gitconfig'), '');
const env = { ...process.env, GIT_CONFIG_GLOBAL: join(tmp, 'gitconfig'), GIT_CONFIG_NOSYSTEM: '1', GIT_TERMINAL_PROMPT: '0' };
for (const name of Object.keys(env)) if (/^(GITHUB_REPOSITORY|GH_.*|(https?|no|all)_proxy)$/i.test(name)) delete env[name];
const git = (cwd, ...args) => execFileSync('git', args, { cwd, env, encoding: 'utf8' }).trim();
execFileSync('ssh-keygen', ['-q', '-t', 'ed25519', '-N', '', '-C', 'maintainer', '-f', join(tmp, 'key')]);
git(plain, 'init', '-q');
for (const [key, value] of [['user.name', 'Maintainer'], ['user.email', 'maintainer@example.invalid'], ['gpg.format', 'ssh'],
  ['user.signingkey', join(tmp, 'key.pub')], ['core.autocrlf', 'false']]) git(plain, 'config', key, value);
git(plain, 'commit', '-q', '--allow-empty', '-m', 'the last release');
const old = git(plain, 'rev-parse', 'HEAD');
git(plain, 'add', '-A');
git(plain, 'commit', '-q', '-m', 'the commit to release');
const now = git(plain, 'rev-parse', 'HEAD');

// The statements that make a tag, whole, from the first line to the last. They
// are the same but for the tag and what it says, and nothing else makes one.
const page = read('docs/RELEASING.md');
const statements = [...page.matchAll(/^if \("\$\(git -c 'alias\.checks=.*\n(?:.*\n)*?\} else .*\n/gm)].map(([text]) => text)
  .filter((text) => text.includes('git tag -s'));
const tags = statements.map((text) => /^git tag -s (v[0-9.]+(?:-rc[0-9]+)?) -m "[^"]+"$/m.exec(text)[1]);
assert.equal(statements.length, 2, 'docs/RELEASING.md makes a tag by two statements');
assert.equal(tags[0], `${tags[1]}-rc1`);
assert.equal(...statements.map((text) => text.replace(/^git tag -s .*$/m, 'git tag -s')), 'the two statements differ');
assert.equal(page.split('git tag -s').length, 3, 'a tag is made by something else too');

// GitHub, as far as it is asked. Runs are given newest last, and answered
// newest first, as GitHub does; jobs come two to a page.
class Hub {
  main = now;
  runs = new Map();
  jobs = new Map();
  issues = [];
  did = [];
  asked = 0;
  answers = Infinity; // how many questions it answers before it is silent
  silent = 0; // and how many it does not answer then
  later = null; // what happens after a while
  codeql = 'active';
  constructor(dir) {
    this.dir = dir;
    this.server = http.createServer((request, response) => {
      let text = '';
      request.on('data', (data) => { text += data; });
      request.on('end', () => this.#answer(request, text && JSON.parse(text), response));
    });
  }

  listen() { return new Promise((done) => { this.server.listen(0, '127.0.0.1', done); }); }

  run(file, event, status, conclusion, jobs = {}, { commit = now, branch = 'main', when = new Date().toISOString() } = {}) {
    const id = this.jobs.size + 1;
    this.jobs.set(id, Object.entries(jobs).map(([name, said]) => ({ name, conclusion: said, html_url: `https://job/${id}` })));
    if (!this.runs.has(file)) this.runs.set(file, []);
    this.runs.get(file).unshift({
      id, event, status, conclusion, html_url: `https://run/${id}`, head_sha: commit, head_branch: branch, created_at: when,
    });
  }

  // Every check passes on the commit.
  passed(commit = now) {
    this.run('ci.yml', 'push', 'completed', 'success', { 'Build and test': 'success', 'Commits signed by our keys': 'skipped' }, { commit });
    this.run('codeql', 'dynamic', 'completed', 'success', { 'Analyze (actions)': 'success', 'Analyze (go)': 'success' }, { commit });
    for (const file of scheduled) this.run(file, 'workflow_dispatch', 'completed', 'success', nightly[file], { commit });
    return this;
  }

  #answer(request, sent, response) {
    const url = new URL(request.url);
    const say = (code, body, headers = {}) => {
      response.writeHead(code, { 'content-type': 'application/json', connection: 'close', ...headers });
      response.end(JSON.stringify(body));
    };
    this.asked++;
    if (this.asked > this.answers && this.silent-- > 0) return say(502, { message: 'no answer' });
    if (this.asked === this.later?.after) this.later.then(this);
    const ask = url.searchParams;
    const base = `/repos/${repository}/`;
    const path = url.host === 'api.github.localhost' && url.pathname.startsWith(base) ? url.pathname.slice(base.length) : '';
    const parts = path.split('/');
    const issue = this.issues.find((one) => one.number === Number(parts[1]));
    switch (`${request.method} ${path.replace(/\/(?!(runs|jobs|workflows|main|comments)(\/|$))[^/]+/g, '/*')}`) {
      case 'GET commits/main': return say(200, { sha: this.main });
      case 'GET actions/workflows': return say(200, { workflows: [
        ...files.map((file, i) => ({ id: i + 1, name: nameOf(file), path: `.github/workflows/${file}`, state: 'active' })),
        { id: 700, name: 'Dependency Graph', path: 'dynamic/dependabot/update-graph', state: 'active' },
        { id: 701, name: 'CodeQL', path: 'dynamic/github-code-scanning/codeql', state: this.codeql },
      ] });
      case 'GET actions/workflows/*/runs': {
        const file = parts[2] === '701' ? 'codeql' : parts[2];
        const since = (ask.get('created') ?? '>=0').slice(2);
        return say(200, { workflow_runs: (this.runs.get(file) ?? []).filter((run) => run.head_branch === ask.get('branch')
          && run.head_sha === (ask.get('head_sha') ?? run.head_sha) && run.created_at >= since) });
      }
      case 'GET actions/runs/*/jobs': {
        const all = this.jobs.get(Number(parts[2]));
        const at = Number(ask.get('page') ?? 1);
        const next = new URL(url);
        next.searchParams.set('page', at + 1);
        return say(200, { jobs: all.slice(at * 2 - 2, at * 2) }, all.length > at * 2 ? { link: `<${next}>; rel="next"` } : {});
      }
      case 'GET issues': return say(200, this.issues.filter((one) => one.state === ask.get('state')
        && one.user.login === (ask.get('creator') ?? one.user.login)));
      case 'GET issues/*': return say(200, issue);
      case 'POST issues': {
        const opened = { number: this.issues.length + 1, state: 'open', user: { login: bot }, ...sent };
        this.issues.push(opened);
        this.did.push(`opened ${opened.number}`);
        return say(201, opened);
      }
      case 'POST issues/*/comments':
        this.did.push(`commented ${issue.number}`);
        this.comment = sent.body;
        return say(201, {});
      case 'PATCH issues/*':
        Object.assign(issue, sent);
        this.did.push(`${sent.state ?? 'wrote'} ${issue.number}`);
        return say(200, issue);
      default:
        this.did.push(`was asked ${request.method} ${request.url}`);
        return say(404, {});
    }
  }

  // Runs a program in the checkout, with this as its GitHub.
  start(program, args, input = '', more = {}) {
    return new Promise((done, fail) => {
      const child = spawn(program, args, { cwd: join(this.dir, 'scripts'), env: {
        ...env, GH_HOST: 'github.localhost', GH_TOKEN: 'none', GH_CONFIG_DIR: join(tmp, 'gh'), GH_NO_UPDATE_NOTIFIER: '1',
        HTTP_PROXY: `http://127.0.0.1:${this.server.address().port}`, MAIN_CHECKS_PAUSE: '0', MAIN_CHECKS_TRIES: '3', ...more,
      } });
      let out = '';
      let err = '';
      child.stdout.on('data', (data) => { out += data; });
      child.stderr.on('data', (data) => { err += data; });
      child.on('error', fail);
      child.on('close', (code) => done({ code, out: out.replaceAll('\r\n', '\n'), err }));
      // One that ends before it has read its input is told by what it said and
      // how it ended, as any other is.
      child.stdin.on('error', () => {});
      child.stdin.end(input);
    });
  }

  // What the script says: each check that is not green and how it ended.
  async says(...args) {
    const { code, out, err } = await this.start('sh', ['main-checks.sh', ...args]);
    if (code !== 0) {
      assert.equal(out, '', `it failed, and said something all the same:\n${out}`);
      return err.includes('GitHub gave no answer') ? 'silent' : `failed: ${err}`;
    }
    const lines = out.trimEnd().split('\n');
    if (out !== 'green\n') for (const line of lines) assert.match(line, /^[^\t]+\t[^\t]+\thttps:\/\/[^\t]+$/, 'a line without its link');
    return lines.map((line) => line.split('\t').slice(0, 2).join('|')).join(', ');
  }

  async tells(report) {
    this.did = [];
    writeFileSync(join(this.dir, 'report'), report);
    const { code } = await this.start('sh', ['main-checks-issue.sh', '../report'], '', { GITHUB_REPOSITORY: repository });
    return code ? `failed, ${this.did}` : this.did.join(', ');
  }

  // Pastes a statement, and a line after it, which nothing may swallow.
  async makes(statement = statements[1], tag = tags[1]) {
    const shell = process.platform === 'win32' ? 'powershell.exe' : process.env.PWSH || 'pwsh';
    const raw = await this.start(shell, ['-NoProfile', '-NonInteractive', '-Command', '-'], `${statement}\nWrite-Host 'the next line'\n`);
    // On Linux PowerShell switches the cursor keys of a terminal around each
    // program it starts, also where there is none.
    const [out, err] = [raw.out, raw.err].map((text) => text.replace(/\x1b\[\?1[hl]/g, ''));
    const said = `${out}\n${err}`;
    const [made] = git(this.dir, 'tag', '-l', '--format=%(refname:short) %(objectname) %(*objectname)').split('\n');
    assert.match(out, /^the next line$/m, said);
    const stopped = /STOP: a check on main is not green, or gave no answer; no tag was made/.test(said);
    if (!made) return stopped ? 'no tag' : `no tag, and it did not say why: ${said}`;
    assert.ok(made.startsWith(`${tag} `) && made.endsWith(git(this.dir, 'rev-parse', 'HEAD')), made);
    assert.match(git(this.dir, 'cat-file', '-p', tag), /BEGIN SSH SIGNATURE/);
    return stopped ? 'a tag, and STOP' : 'a tag';
  }
}
// The jobs of each workflow with a schedule, by the names it gives them.
const nightly = {
  'security-watch.yml': { 'Known vulnerabilities (main)': 'success', 'Known vulnerabilities (release)': 'success' },
  'pinned-versions.yml': { 'What is behind': 'success' },
};
const watch = (main, release) => ({ 'Known vulnerabilities (main)': main, 'Known vulnerabilities (release)': release });

const cases = new Map();
const add = (name, run) => { assert.ok(!cases.has(name), name); cases.set(name, run); };

add('all passed: green', async (hub) => {
  hub.passed();
  assert.equal(await hub.says(), 'green');
  assert.equal(await hub.says(now), 'green');
  assert.equal(await hub.says('HEAD', 'now'), 'green');
});
add("a merge whose own run is red, and the next one's that ends it", async (hub) => {
  hub.passed();
  hub.run('ci.yml', 'push', 'completed', 'failure', { 'Build and test': 'failure', 'Install on Linux': 'success', 'Windows package': 'cancelled' });
  assert.equal(await hub.says(), 'CI: Build and test|failure, CI: Windows package|cancelled');
  hub.run('ci.yml', 'push', 'completed', 'success', { 'Build and test': 'success' });
  hub.run('ci.yml', 'pull_request', 'completed', 'failure', { 'Build and test': 'failure' });
  assert.equal(await hub.says(), 'green', "a pull request's red run is not main's");
});
add('CI on main that was cancelled before it began', async (hub) => {
  hub.passed();
  hub.run('ci.yml', 'push', 'completed', 'cancelled');
  assert.equal(await hub.says(), 'CI: the run itself|cancelled');
  hub.run('ci.yml', 'push', 'completed', 'success', { 'Build and test': 'success' });
  hub.run('codeql', 'dynamic', 'completed', 'cancelled');
  assert.equal(await hub.says(now), 'CodeQL: the run itself|cancelled');
});
add('CodeQL red, green again without one of its languages, and switched off', async (hub) => {
  hub.passed();
  hub.run('codeql', 'dynamic', 'completed', 'failure', { 'Analyze (actions)': 'success', 'Analyze (go)': 'failure' });
  assert.equal(await hub.says(), 'CodeQL: Analyze (go)|failure');
  hub.run('codeql', 'dynamic', 'completed', 'success', { 'Analyze (actions)': 'success' });
  assert.equal(await hub.says(), 'green');
  hub.codeql = 'disabled_manually';
  assert.equal(await hub.says(), 'CodeQL|is switched off');
  assert.equal(await hub.says(now), 'CodeQL|is switched off');
});
add('a scheduled job that failed is red until the same job passes on main', async (hub) => {
  const file = 'security-watch.yml';
  hub.passed();
  hub.run(file, 'schedule', 'completed', 'failure', watch('success', 'failure'));
  const red = 'Security watch: Known vulnerabilities (release)|failure';
  assert.equal(await hub.says(), red);
  hub.run(file, 'workflow_dispatch', 'completed', 'success', watch('success', 'success'), { branch: 'work' });
  assert.equal(await hub.says(), red, 'green on another branch');
  hub.run(file, 'schedule', 'completed', 'success', watch('success', 'skipped'));
  assert.equal(await hub.says(), red, 'a skipped job has said nothing');
  hub.run(file, 'schedule', 'completed', 'cancelled');
  assert.equal(await hub.says(), red, 'nor has a run that was cancelled before it began');
  hub.run(file, 'schedule', 'completed', 'cancelled', watch('cancelled', 'success'));
  assert.equal(await hub.says(), 'Security watch: Known vulnerabilities (main)|cancelled');
  hub.run(file, 'workflow_dispatch', 'completed', 'success', watch('success', 'success'));
  assert.equal(await hub.says(), 'green');
});
add('a workflow GitHub could not read has no jobs, and says so', async (hub) => {
  hub.passed();
  hub.run('pinned-versions.yml', 'schedule', 'completed', 'startup_failure');
  assert.equal(await hub.says(), 'Pinned versions: the run itself|startup_failure');
  hub.run('pinned-versions.yml', 'schedule', 'completed', 'success', nightly['pinned-versions.yml']);
  assert.equal(await hub.says(), 'green');
});
add('a run that never ends is not green, and one that ends while it waits is read', async (hub) => {
  hub.passed();
  hub.run('security-watch.yml', 'workflow_dispatch', 'in_progress', null, watch(null, null));
  assert.match(await hub.says(), /^Security watch\|still running(, |$)/);
  hub.asked = 0;
  assert.equal(await hub.says('HEAD', 'now'), 'Security watch|still running');
  const once = hub.asked;
  hub.asked = 0;
  assert.equal(await hub.says('HEAD'), 'Security watch|still running');
  assert.equal(hub.asked, once + 2 * 3, 'now looks once, and without it three workflows are read twice more');
  // It ends once the first look at the runs, five questions, is over.
  hub.asked = 0;
  hub.later = { after: 6, then: () => {
    const [run] = hub.runs.get('security-watch.yml');
    Object.assign(run, { status: 'completed', conclusion: 'success' });
    for (const job of hub.jobs.get(run.id)) job.conclusion = 'success';
  } };
  assert.equal(await hub.says('HEAD'), 'green');
});
add('a workflow that has stopped, and a job of one that has', async (hub) => {
  hub.passed();
  hub.runs.delete('security-watch.yml');
  const days = (n) => ({ when: new Date(Date.now() - n * 864e5).toISOString() });
  hub.run('security-watch.yml', 'schedule', 'completed', 'success', watch('success', 'success'), days(10.1));
  assert.equal(await hub.says(), 'Security watch|has not run');
  hub.run('security-watch.yml', 'schedule', 'completed', 'success', watch('success', 'success'), days(8));
  assert.equal(await hub.says(), 'green');
  hub.runs.delete('security-watch.yml');
  hub.run('security-watch.yml', 'schedule', 'completed', 'success', watch('success', 'skipped'));
  assert.equal(await hub.says(), 'Security watch: Known vulnerabilities (release)|has not run');
});
// Nine questions on how main stands and eight on one commit, in parts that run
// beside each other.
for (const [args, questions] of [[[], 9], [[now], 8]]) {
  for (let part = 0; part < 3; part++) {
    add(`GitHub that does not answer, at question ${part + 1}, ${part + 4} and so on of ${questions}`, async (hub) => {
      hub.passed();
      for (let first = part; first < questions; first += 3) {
        Object.assign(hub, { asked: 0, answers: first, silent: 3 });
        assert.equal(await hub.says(...args), 'silent', `after ${first} answers`);
      }
      Object.assign(hub, { asked: 0, answers: part, silent: 2 });
      assert.equal(await hub.says(...args), 'green', 'it answers at the third time');
      assert.equal(hub.asked, questions + 2);
    });
  }
}
add('on one commit: its own checks alone, and only those of the commit GitHub\'s main is on', async (hub) => {
  hub.passed(old);
  assert.equal(await hub.says(now), ['CI|has not run on this commit', 'CodeQL|has not run on this commit',
    'Security watch|has not run on this commit, so start it: gh workflow run security-watch.yml'].join(', '));
  hub.passed(now);
  hub.main = old;
  assert.equal(await hub.says(now), 'main|is on another commit');
  assert.equal(await hub.says(old), 'green');
});
add('a program that ends without reading its input is heard all the same', async (hub) => {
  // More than a pipe holds, so the end always comes before all of it is written.
  const { code, out } = await hub.start('sh', ['-c', 'echo said; exit 3'], 'x'.repeat(1 << 22));
  assert.deepEqual([code, out], [3, 'said\n']);
});
add('words it does not know', async (hub) => {
  hub.passed();
  assert.match(await hub.says('HEAD', 'soon'), /^failed: usage/);
  assert.match(await hub.says('HEAD', 'now', 'x'), /^failed: usage/);
  assert.match(await hub.says('v9.9.9'), /^failed/);
  assert.equal(hub.asked, 0);
});

// The issue.
const red = (n, how = 'failure') => `Security watch: Known vulnerabilities (main)\t${how}\thttps://job/${n}\n`;
add('one issue opens, moves its links in silence, says what changed, and closes', async (hub) => {
  hub.issues.push({ number: 1, title, body: 'mine', state: 'open', user: { login: 'stranger' } });
  hub.issues.push({ number: 2, title: 'Pinned versions are behind', body: 'pins', state: 'open', user: { login: bot } });
  assert.equal(await hub.tells('green\n'), '', 'green, and nothing was open');
  assert.equal(await hub.tells(red(1)), 'opened 3', "whatever a stranger's or another of the bot's says");
  assert.equal(hub.issues[2].title, title);
  assert.match(hub.issues[2].body, /^- \[Security watch: Known vulnerabilities \(main\)\]\(https:\/\/job\/1\): failure$/m);
  assert.equal(await hub.tells(red(2)), 'wrote 3', 'red the next night too: no mail');
  assert.match(hub.issues[2].body, /https:\/\/job\/2/);
  assert.doesNotMatch(hub.issues[2].body, /https:\/\/job\/1/);
  assert.equal(await hub.tells(`CI: Build and test\tfailure\thttps://job/3\n${red(3)}`), 'commented 3, wrote 3', 'another is red as well');
  assert.match(hub.comment, /CI: Build and test/);
  assert.equal(await hub.tells(`CI: Build and test\tcancelled\thttps://job/3\n${red(3)}`), 'commented 3, wrote 3', 'another ending is news');
  assert.equal(await hub.tells(''), 'failed, ', 'an empty report closes nothing');
  assert.equal(await hub.tells('something else\n'), 'failed, ', 'nor does one it cannot read');
  assert.equal(await hub.tells('green\n'), 'commented 3, closed 3');
  assert.equal(await hub.tells(red(4)), 'opened 4', 'red again: a new one');
  assert.deepEqual(hub.issues.slice(0, 2).map((one) => one.body + one.state), ['mineopen', 'pinsopen']);
});
add('GitHub that does not answer opens and closes no issue', async (hub) => {
  hub.issues.push({ number: 1, title, body: 'x', state: 'open', user: { login: bot } });
  Object.assign(hub, { answers: 0, silent: 9 });
  assert.equal(await hub.tells('green\n'), 'failed, ');
  assert.equal(await hub.tells(red(1)), 'failed, ');
});

// The tag.
add('a tag where every check passed on this commit, for the dry run and the release', async (hub) => {
  hub.passed();
  assert.equal(await hub.makes(statements[0], tags[0]), 'a tag');
  git(hub.dir, 'tag', '-d', tags[0]);
  assert.equal(await hub.makes(), 'a tag');
});
add('no tag where the checks passed on an older commit only', async (hub) => {
  hub.passed(old);
  assert.equal(await hub.makes(), 'no tag');
  assert.equal(await hub.makes(statements[0], tags[0]), 'no tag');
});
add('no tag on a commit that only the main here holds', async (hub) => {
  hub.passed();
  git(hub.dir, 'commit', '-q', '--allow-empty', '-m', 'meant for a branch');
  assert.equal(await hub.makes(), 'no tag');
});
add('a tag all the same: what the new release cures, and a version that is behind', async (hub) => {
  hub.passed();
  hub.run('security-watch.yml', 'workflow_dispatch', 'completed', 'failure', watch('success', 'failure'));
  for (const file of outside) hub.run(file, 'schedule', 'completed', 'failure', { 'What is behind': 'failure' });
  assert.equal(await hub.makes(), 'a tag');
  assert.equal(await hub.says(), 'Pinned versions: What is behind|failure, Security watch: Known vulnerabilities (release)|failure');
});
add('no tag where this one has a known vulnerability', async (hub) => {
  hub.passed();
  hub.run('security-watch.yml', 'workflow_dispatch', 'completed', 'failure', watch('failure', 'success'));
  assert.equal(await hub.makes(), 'no tag');
});
add("no tag where the merge's own run is red", async (hub) => {
  hub.passed();
  hub.run('ci.yml', 'push', 'completed', 'failure', { 'Build and test': 'success', 'Static and vulnerability analysis': 'failure' });
  assert.equal(await hub.makes(), 'no tag');
});
add('no tag where CodeQL is red', async (hub) => {
  hub.passed();
  hub.run('codeql', 'dynamic', 'completed', 'failure', { 'Analyze (go)': 'failure' });
  assert.equal(await hub.makes(), 'no tag');
});
add('no tag where GitHub does not answer', async (hub) => {
  hub.passed();
  Object.assign(hub, { answers: 5, silent: 99 });
  assert.equal(await hub.makes(), 'no tag');
});

// The workflow that opens the issue: every check that runs on main by itself
// starts it, and the token that writes has main's two scripts beside it and
// nothing from the run that ended.
add('main-checks.yml watches every check that runs on main by itself', () => {
  const text = read('.github/workflows/main-checks.yml');
  const [, named, rest] = /^on:\n {2}workflow_run:\n {4}workflows:\n((?: {6}- .+\n)+)((?: {4}.+\n)+) {2}workflow_dispatch:\n\n/m.exec(text);
  assert.deepEqual(named.trimEnd().split('\n').map((line) => line.slice(8)), ['ci.yml', ...scheduled].map(nameOf).sort());
  assert.equal(rest, '    types: [completed]\n    branches: [main]\n');
  assert.match(text, /^permissions: \{\}$/m);
  const jobs = text.slice(text.indexOf('\njobs:\n')).replace(/^ *#.*\n/gm, '');
  assert.equal(jobs.match(/^ {2}\S/gm).length, 1);
  assert.match(jobs, /^ {4}if: github\.event_name == 'workflow_dispatch' \|\| github\.event\.workflow_run\.event != 'pull_request'$/m);
  const steps = jobs.split('\n      - name: ').slice(1);
  assert.deepEqual(steps.map((step) => /github\.token/.test(step)), [false, true, true]);
  assert.match(steps[0], /\n {10}git fetch -q --depth 1 origin main\n {10}git checkout -q FETCH_HEAD\n/);
  assert.match(steps[1], /\n {8}run: sh scripts\/main-checks\.sh > "\$\{RUNNER_TEMP\}\/report"\n/);
  assert.match(steps[2], /\n {8}run: sh scripts\/main-checks-issue\.sh "\$\{RUNNER_TEMP\}\/report"\n/);
  assert.equal(jobs.match(/run:/g).length, 3);
  assert.doesNotMatch(jobs, /uses:|continue-on-error/);
  assert.equal(jobs.match(/workflow_run/g).length, 1, 'something is taken from the run that ended');
});
add('what a release cures, and what is outside it, are named as they are', () => {
  const [, workflow, job] = /^cured='([^':]+): ([^']+)'$/m.exec(script);
  const text = read('.github/workflows/security-watch.yml');
  assert.equal(workflow, nameOf('security-watch.yml'));
  assert.match(text, /^ {4}name: Known vulnerabilities \(\$\{\{ matrix\.where \}\}\)$/m);
  assert.match(text, /^ {8}where: \[main, release\]$/m);
  assert.equal(job, 'Known vulnerabilities (release)');
  assert.deepEqual(Object.keys(nightly).sort(), scheduled, 'this test knows the jobs of every scheduled workflow');
  assert.match(read('.github/workflows/pinned-versions.yml'), /^ {4}name: What is behind$/m);
  for (const file of outside) assert.ok(scheduled.includes(file), file);
});
add('the token to write issues is in two workflows, and each merge keeps its own run', () => {
  assert.deepEqual(files.filter((file) => /^ *issues: write$/m.test(read(`.github/workflows/${file}`))), ['main-checks.yml', 'pinned-versions.yml']);
  assert.match(read('.github/workflows/ci.yml'),
    /^concurrency:\n {2}group: \$\{\{ github\.workflow \}\}-\$\{\{ github\.event_name == 'pull_request' && github\.ref \|\| github\.sha \}\}$/m);
});

const chosen = [...cases].filter(([name]) => name.includes(only)).reverse(); // the longest are the last
assert.ok(chosen.length, `no case is called ${only}`);
let wrong = 0;
let n = 0;
await Promise.all(Array.from({ length: Math.min(8, availableParallelism()) }, async () => {
  for (let next = chosen.shift(); next; next = chosen.shift()) {
    const [name, run] = next;
    const hub = new Hub(join(tmp, `case-${++n}`));
    cpSync(plain, hub.dir, { recursive: true });
    await hub.listen();
    try {
      await run(hub);
      assert.deepEqual(hub.did.filter((one) => one.startsWith('was asked')), []);
      console.log(`ok    ${name}`);
    } catch (error) {
      wrong++;
      console.log(`WRONG ${name}: ${error.message}`);
    } finally {
      hub.server.close();
    }
  }
}));
if (wrong) {
  console.error(`${wrong} of ${n} cases are wrong.`);
  process.exitCode = 1;
} else console.log(`All ${n} cases are right.`);
