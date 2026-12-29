# Contributing

These are the rules for everybody who changes this repository. Read
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and
[docs/STATUS.md](docs/STATUS.md) before you change code. Report a security
problem as [SECURITY.md](SECURITY.md) says, never in a public issue or pull
request.

## What every change keeps

Mohur is self-hosted. Security comes first, and it must stay simple to use:
every check runs automatically, and a person is asked something only when a
real change happened. Prefer removing a feature to adding a step.

- No cryptography of our own. Messages use libsignal unchanged; signatures are
  Ed25519 over the length-prefixed format in `internal/proto`; files use
  AES-256-GCM with a fresh key each.
- Servers never hold plaintext, message keys or file keys, in storage, logs or
  tests' output. A device without a certificate from its pinned organization
  key is refused, and a partner's key never changes without an admin's accept.
- Mohur never goes back to an older release, and an upgrade goes straight to
  the latest, past any between. A change to what the server stores migrates,
  when the database opens, from what every older release wrote, and never
  assumes the releases between ran.
- Dependencies stay few: bbolt and the Go x/ modules on the server; Electron
  and libsignal in the app. A new one needs a reason, an exact version and,
  when it ships, its licence in `docs/third-party/`. Tests hold that folder to
  what ships.
- Every version is written down exactly, and none moves by itself. Once a week
  the issue "Pinned versions are behind" says which have a newer one. Read what
  changed, then move it in a pull request, or hold it in
  `scripts/pins-held.json` with the reason and the day to look again, within
  100 days.
- No third-party action in a workflow: every step is a shell command. Runners
  and tools are named by version, each job asks only for the rights it needs,
  and a job that runs on every pull request is required on `main`.
- Never commit keys, databases, `.env` files, lab state, real messages, or
  facts about real servers: addresses, accounts, paths. Keep caches, downloads,
  lab state and builds in `.work/`.
- Everything in the repository is in English.

## Prove it

- Security changes need success, refusal, malformed-input and abuse tests.
  Break the code on purpose and show the tests catch it, then restore it. A
  break that nothing catches gets a test, or a comment that says why the code
  is right.
- A sentence that promises something in a document has a test behind it.
- What reads data from outside has a fuzz test beside its other tests, with
  examples of what it takes and refuses. CI runs each for a few seconds; run
  yours for longer before it is pushed: `sh scripts/fuzz.sh 5m FuzzName`.
  An input that fails is written into `testdata/fuzz`: commit it with the fix.
  CI's log is public, so it names a test that fails and not the input.
- Run `scripts/check.ps1 -Analysis` before a commit. CI runs the same script.
  It takes Go, Node and four tools in the versions CI has, and says how to get
  one that is missing or another version. The app window and the admin pages
  are tested in the Chrome, Edge or Chromium of the machine, without a window;
  `MOHUR_BROWSER` names one that lies elsewhere. A page that changes how it
  behaves gets its test in `client/test/admin-page.test.mjs` or
  `window-page.test.mjs`.
- CI adds the race detector, random input for the fuzz tests, an install on
  Linux, the release built on two systems, the Windows package, and the tests
  of the scripts: after a change to a script, run the test beside it, which
  has the same name and `-test`.

## Branches, commits and pull requests

- Branch from an up-to-date `main` as `topic/mohur-<purpose>-<YYYY-MM-DD>`,
  for one purpose. Check that you are on it before you commit: a failed
  `git switch -c` leaves you on `main`.
- Stage explicit paths, never `git add -A`, and read `git diff --cached`.
- Sign every commit with the Denyfirst identity. The maintainer signs what
  comes from anywhere else. CI checks each against the keys that `main` trusts
  already.
- The subject says why, in the imperative, in at most 72 characters. A message
  holds the reason for the change and nothing else: no attribution trailers, no
  session or account identifiers, no link a reader cannot follow. No branch,
  commit, pull request, comment, file or document names a tool that helped to
  write it.
- Open a pull request with the template's sections: what was wrong, what
  changes, how it was checked, limits and recovery.
- Merge commits only, once every check on the head is there and green: one that
  never started shows no red. Merge the commit whose checks you read, with
  `gh pr merge N --merge --match-head-commit SHA`, and read `MERGED` back
  before a branch goes. Never squash, rebase, force-push, auto-merge or use an
  admin bypass. A check that is red on `main` too is fixed on `main` first.
- A merge runs CI on `main` once more, and nobody waits for that. When a check
  there is not green, the issue "A check on main is not green" says so: find
  out why before the next change. It closes by itself.
- A red check is a finding, not a reason to run it again until it is green. A
  new test that talks over a network or waits for something runs many times
  before it is pushed: `go test -run '^TestName$' -count=10 -cpu 1,2,4`. A
  server tells its partners of a change of people, devices or access in the
  background: a test calls `quiet` after such a change, before it looks at
  what the other server shows, stops a server or ends a connection.
- A job in CI that is split or renamed keeps its required name: a last job of
  that name, with `if: always()`, fails unless every part ended in `success`.
- Releases follow [docs/RELEASING.md](docs/RELEASING.md). Only a maintainer
  creates a release tag, runs `release.ps1` or uses the release key.

## Other repositories

Porch, Keybash, Rootwell and the other Denyfirst repositories are read-only
references: never edit their files, branches or settings from here.
