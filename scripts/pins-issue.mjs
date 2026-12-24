// Keeps the one issue that says which pinned versions are behind: opens it,
// changes its list when the list changed, and closes it when nothing is behind
// any more.
//
//   node scripts/pins-issue.mjs open REPORT
//   node scripts/pins-issue.mjs close
//
// GH_TOKEN may write issues and GITHUB_REPOSITORY names the repository. The
// report is the table of pins.mjs. This is a script of its own so that the
// token is not there while that one asks the network.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

export const title = 'Pinned versions are behind';
const author = 'github-actions[bot]';
const intro = `Nothing in this repository moves to a new version by itself. The weekly look found that something it pins is behind.

Read what changed in it. Then move it in a pull request of its own, or hold it in \`scripts/pins-held.json\` with the reason and the day to look again. This issue closes by itself once nothing is behind.
`;

// Does what is asked and says what it did. Anybody can open an issue with this
// title here, so only one that this job opened itself counts.
export async function keep({ call, action, report }) {
  if (action !== 'open' && action !== 'close') throw new Error('say open or close');
  const page = await call('GET', `issues?state=open&creator=${encodeURIComponent(author)}&per_page=100`);
  const mine = page.filter((one) => one.title === title && one.user?.login === author && !one.pull_request);
  if (mine.length === 0 && page.length === 100) throw new Error('more open issues of this job than one page shows');
  const [open] = mine;
  if (action === 'close') {
    if (!open) return 'nothing is behind, and no issue is open';
    await call('POST', `issues/${open.number}/comments`, { body: 'Nothing is behind any more.' });
    await call('PATCH', `issues/${open.number}`, { state: 'closed' });
    return `closed issue ${open.number}`;
  }
  if (!report?.startsWith('| Pinned |')) throw new Error('the report is not a table of pins.mjs');
  const body = `${intro}\n${report.trim()}\n`;
  if (!open) return `opened issue ${(await call('POST', 'issues', { title, body })).number}`;
  if ((open.body ?? '').replaceAll('\r\n', '\n').trim() === body.trim()) return `issue ${open.number} says so already`;
  await call('PATCH', `issues/${open.number}`, { body });
  await call('POST', `issues/${open.number}/comments`, { body: 'The list above has changed.' });
  return `changed issue ${open.number}`;
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const { GH_TOKEN: token, GITHUB_REPOSITORY: repository } = process.env;
  if (!token || !/^[\w.-]+\/[\w.-]+$/.test(repository ?? '')) throw new Error('GH_TOKEN and GITHUB_REPOSITORY are needed');
  const [action, report] = process.argv.slice(2);
  console.log(await keep({
    action,
    report: action === 'open' ? readFileSync(report, 'utf8') : undefined,
    call: async (method, path, body) => {
      const answer = await fetch(`https://api.github.com/repos/${repository}/${path}`, {
        method,
        redirect: 'error',
        signal: AbortSignal.timeout(30000),
        headers: { accept: 'application/vnd.github+json', authorization: `Bearer ${token}`, 'x-github-api-version': '2022-11-28' },
        body: body && JSON.stringify(body),
      });
      if (!answer.ok) throw new Error(`GitHub answered ${answer.status} to ${method} ${path.split('?')[0]}`);
      return answer.json();
    },
  }));
}
