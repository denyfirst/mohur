// Says which of the versions this repository pins are behind: Go and its
// modules, the tools and the Node.js that CI installs, and the npm packages of
// the app and of what packs it. Nothing here moves a version: somebody reads
// what changed and moves it in a pull request, or holds it in
// scripts/pins-held.json with the reason and the day to look again.
//
//   node scripts/pins.mjs
//
// It prints a Markdown table and ends with 0 when nothing is behind, 3 when
// something is, and 1 when a pin could not be read or an answer did not come.
// The table is posted as an issue, so what goes into it is this repository's
// own text or an answer that has the form of a version.
import { execFile } from 'node:child_process';
import { readFileSync, readdirSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { promisify } from 'node:util';

const workflows = '.github/workflows';
const packages = ['client/package.json', 'packaging/windows/package.json'];
const heldFile = 'scripts/pins-held.json';
const exact = /^\d{1,6}(\.\d{1,6}){2}$/;
const moduleVersion = /^v\d{1,6}(\.\d{1,6}){2}(-[0-9A-Za-z.-]{1,60})?$/;
const modulePath = /^[a-z0-9-]+(\.[a-z0-9-]+)+(\/[A-Za-z0-9._-]+)+$/;
const npmName = /^(@[a-z0-9-]+\/)?[a-z0-9][a-z0-9._-]*$/;

const numbers = (version) => version.split('.').map(Number);
export function newer(a, b) {
  const [x, y] = [numbers(a), numbers(b)];
  const at = x.findIndex((one, i) => one !== y[i]);
  return at >= 0 && x[at] > y[at];
}
const highest = (versions) => versions.reduce((best, one) => (best && !newer(one, best) ? best : one), '');

// Every pin of the repository. One that cannot be read, or that stands in two
// places with two versions, is an error: it would be watched no more.
export function readPins(files) {
  const pins = [];
  const add = (kind, name, from, version, file) => {
    const seen = pins.find((pin) => pin.name === name);
    if (!seen) {
      pins.push({ kind, name, from, version, files: [file] });
    } else if (seen.version !== version || seen.from !== from) {
      throw new Error(`${name} is ${seen.version} in ${seen.files[0]} and ${version} in ${file}`);
    } else if (!seen.files.includes(file)) {
      seen.files.push(file);
    }
  };
  const lines = (file) => files.read(file).replaceAll('\r\n', '\n').split('\n');

  let go = false;
  let inside = false;
  for (const raw of lines('go.mod')) {
    const line = raw.replace(/\/\/.*$/, '').trim();
    if (line === '' || /^module \S+$/.test(line)) continue;
    if (line === 'require (' && !inside) {
      inside = true;
    } else if (line === ')' && inside) {
      inside = false;
    } else if (/^go \S+$/.test(line) && !inside && !go && exact.test(line.slice(3))) {
      go = true;
      add('go', 'Go', 'go', line.slice(3), 'go.mod');
    } else {
      const entry = inside ? line : /^require (.+)$/.exec(line)?.[1] ?? '';
      const [path, version, ...rest] = entry.split(/\s+/);
      if (rest.length > 0 || !modulePath.test(path) || !moduleVersion.test(version ?? '')) {
        throw new Error(`go.mod: a line this check cannot read: ${line}`);
      }
      add('module', path, path, version, 'go.mod');
    }
  }
  if (!go) throw new Error('go.mod: no Go version');

  // Workflows bring in only Go tools by version and Node.js. Whatever else one
  // fetches would be a pin that nobody watches.
  for (const name of files.list(workflows).filter((one) => /\.ya?ml$/.test(one)).sort()) {
    const file = `${workflows}/${name}`;
    for (const line of lines(file)) {
      if (/^\s*#/.test(line)) continue;
      const refuse = () => { throw new Error(`${file}: something without a version this check can read: ${line.trim()}`); };
      if (/\buses:|\bnpx\b|\bnpm (i|install|exec|x)\b/.test(line)) refuse();
      if (/\bgo (install|run|get)\b.*@/.test(line)) {
        const [, path, version] = /\bgo install (\S+)@(\S+)$/.exec(line.trimEnd()) ?? [];
        const module = path?.replace(/\/cmd\/[^/]+$/, '') ?? '';
        if (!modulePath.test(module) || !moduleVersion.test(version)) refuse();
        add('module', path.slice(path.lastIndexOf('/') + 1), module, version, file);
      }
      const rest = line.replaceAll('https://github.com/${GITHUB_REPOSITORY}.git', '')
        .replaceAll('http.https://github.com/.extraheader=', '');
      if (/https?:/.test(rest)) {
        const [, folder, version] = /\shttps:\/\/nodejs\.org\/dist\/v([^/\s]+)\/node-v([^/\s]+)-(?:linux-x64\.tar\.xz|win-x64\.zip)(\s|$)/.exec(rest) ?? [];
        if (folder !== version || !exact.test(version ?? '')) refuse();
        add('node', 'Node.js', 'node', version, file);
      }
    }
  }

  for (const file of packages) {
    const holds = JSON.parse(files.read(file));
    const addPackage = (kind, name, version) => {
      if (!npmName.test(name) || !exact.test(version)) {
        throw new Error(`${file}: a package without an exact version: ${name} ${version}`);
      }
      add(kind, kind === 'override' ? `${name} (override)` : name, name, version, file);
    };
    for (const list of Object.keys(holds).filter((key) => /dependencies$/i.test(key))) {
      for (const [name, version] of Object.entries(holds[list])) addPackage('npm', name, version);
    }
    // An override's name may say which versions it replaces, and may hold a
    // list for one package alone.
    const addOverrides = (list) => {
      for (const [key, value] of Object.entries(list)) {
        if (typeof value === 'object') addOverrides(value);
        else addPackage('override', key.replace(/(?<=.)@.*$/, ''), value);
      }
    };
    addOverrides(holds.overrides ?? {});
  }
  return pins;
}

const day = 24 * 60 * 60 * 1000;
const isDate = (text) => /^\d{4}-\d{2}-\d{2}$/.test(text) && !Number.isNaN(Date.parse(text)) &&
  new Date(text).toISOString().startsWith(text);

// The versions somebody decided to stay behind. Each names the newer version
// it was decided against, so it ends when a still newer one is out, and on the
// day it says, 100 days on at the latest.
export function readHeld(files, pins, today) {
  const held = JSON.parse(files.read(heldFile));
  if (!Array.isArray(held)) throw new Error(`${heldFile}: not a list`);
  const names = new Set();
  for (const one of held) {
    const refuse = (why) => { throw new Error(`${heldFile}: ${one?.pin}: ${why}`); };
    if (Object.keys(one ?? {}).sort().join() !== 'again,against,decided,pin,reason,stays') {
      refuse('it holds pin, stays, against, decided, again and reason, and nothing else');
    }
    const pin = pins.find((other) => other.name === one.pin);
    if (!pin || names.has(one.pin)) refuse('not one version this repository pins');
    names.add(one.pin);
    if (one.stays !== pin.version) refuse(`it is pinned to ${pin.version} now`);
    if (typeof one.against !== 'string' || one.against === one.stays) refuse('it names no newer version');
    if (typeof one.reason !== 'string' || one.reason.trim() === '') refuse('no reason');
    if (!isDate(one.decided) || one.decided > today) refuse('decided is not a day up to today, in UTC');
    if (!isDate(one.again) || one.again <= one.decided || Date.parse(one.again) > Date.parse(one.decided) + 100 * day) {
      refuse('look again within 100 days of the decision');
    }
  }
  return held;
}

const repo = resolve(dirname(fileURLToPath(import.meta.url)), '..');
export const repository = {
  read: (path) => readFileSync(resolve(repo, path), 'utf8'),
  list: (path) => readdirSync(resolve(repo, path)),
};

// Where the newest versions are asked for. The go command asks for a module,
// so a version its author withdrew is not offered as the newest.
const fetched = async (address, accept = '*/*', tries = 3) => {
  try {
    const answer = await fetch(address, { redirect: 'error', signal: AbortSignal.timeout(30000), headers: { accept } });
    if (!answer.ok) throw new Error(`${new URL(address).host} answered ${answer.status}`);
    return await answer.text();
  } catch (error) {
    if (tries === 1) throw new Error(`${error.message} ${error.cause?.code ?? ''}`.trim());
    await new Promise((resume) => setTimeout(resume, 5000));
    return fetched(address, accept, tries - 1);
  }
};
export const upstream = {
  go: () => fetched('https://go.dev/VERSION?m=text'),
  node: () => fetched('https://nodejs.org/dist/index.json'),
  npm: (name) => fetched(`https://registry.npmjs.org/${encodeURIComponent(name)}`, 'application/vnd.npm.install-v1+json'),
  module: async (path, version) => (await promisify(execFile)('go', ['list', '-m', '-u', '-json', `${path}@${version}`],
    { cwd: repo, env: { ...process.env, GOFLAGS: '', GOWORK: 'off' }, timeout: 60000 })).stdout,
};

// One pin's newest version, and what is wrong with the pinned one.
const compare = {
  async go(pin, ask) {
    const newest = /^go(\S+)\n/.exec(await ask.go())?.[1] ?? '';
    if (!exact.test(newest)) throw new Error('go.dev named no version');
    return { newest, behind: newer(newest, pin.version) };
  },
  // The newest that gets fixes for long: Node.js calls it LTS.
  async node(pin, ask) {
    const all = JSON.parse(await ask.node());
    const newest = highest(all.filter((one) => one.lts).map((one) => one.version.slice(1)).filter((one) => exact.test(one)));
    if (!newest) throw new Error('nodejs.org named no version');
    return { newest, behind: newer(newest, pin.version) };
  },
  async module(pin, ask) {
    const answer = JSON.parse(await ask.module(pin.from, pin.version));
    if (answer.Path !== pin.from || answer.Version !== pin.version) throw new Error('the answer is about another module');
    const newest = answer.Update ? answer.Update.Version : pin.version;
    if (typeof newest !== 'string' || !moduleVersion.test(newest)) throw new Error('the answer names no version');
    return { newest, behind: newest !== pin.version, withdrawn: answer.Retracted, givenUp: answer.Deprecated };
  },
  async npm(pin, ask, within = () => true) {
    const answer = JSON.parse(await ask.npm(pin.from));
    if (answer.name !== pin.from) throw new Error('the answer is about another package');
    const known = Object.keys(answer.versions).filter((one) => exact.test(one));
    if (known.length === 0) throw new Error('the answer names no version');
    // One its author calls broken or given up is no version to move to.
    const newest = highest(known.filter((one) => !answer.versions[one].deprecated && within(one))) || pin.version;
    return {
      newest,
      behind: newer(newest, pin.version),
      withdrawn: !known.includes(pin.version),
      givenUp: answer.versions[pin.version]?.deprecated,
    };
  },
  // An override replaces what somebody else's package asks for. A new major
  // version is another interface, and that package decides about it.
  override: (pin, ask) => compare.npm(pin, ask, (one) => numbers(one)[0] === numbers(pin.version)[0]),
};

// Prints the table and returns what the process ends with.
export async function run({ files, ask, today, print, complain }) {
  let pins;
  let held;
  try {
    pins = readPins(files);
    held = readHeld(files, pins, today);
  } catch (error) {
    complain(error.message);
    return 1;
  }
  let toDo = false;
  let failed = false;
  const rows = await Promise.all(pins.map(async (pin) => {
    try {
      const { newest, behind, withdrawn, givenUp } = await compare[pin.kind](pin, ask);
      const hold = held.find((one) => one.pin === pin.name && one.against === newest && today < one.again);
      const wrong = [withdrawn && '**withdrawn by its author**', givenUp && '**given up by its author**',
        behind && '**behind**'].filter(Boolean).join(', ');
      // A hold is about a newer version. It says nothing for one withdrawn.
      const state = wrong === '**behind**' && hold ? `held until ${hold.again}` : wrong || 'current';
      if (state.includes('**')) toDo = true;
      return [newest, state];
    } catch (error) {
      failed = true;
      complain(`${pin.name}: ${error.message}`);
      return ['?', 'no answer'];
    }
  }));
  // Names stand as code: GitHub would tell the owner of an npm scope otherwise.
  print('| Pinned | Where | Version | Newest | State |\n|---|---|---|---|---|');
  pins.forEach((pin, at) => print(`| \`${pin.name}\` | ${pin.files.map((one) => `\`${one}\``).join(', ')} | ` +
    `${pin.version} | ${rows[at][0]} | ${rows[at][1]} |`));
  if (failed) return 1;
  return toDo ? 3 : 0;
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  process.exitCode = await run({
    files: repository,
    ask: upstream,
    today: new Date().toISOString().slice(0, 10),
    print: (line) => console.log(line),
    complain: (line) => console.error(line),
  });
}
