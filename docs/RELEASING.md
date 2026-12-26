# Releasing

A release is the server for Linux (`mohurd`, amd64 and arm64), its
`install.sh`, `BUILD`, which says how they were built, the list of their
SHA-256 hashes, and denyfirst's signature of that list, published on GitHub.
The desktop app reaches people through the Microsoft Store, built from the same
tag. Only a maintainer creates a release tag, runs `release.ps1` or uses the
release key, and nothing is released without the maintainers' agreement.

Two parties make a release and neither can make one alone, as in Porch:

- **`build-release.yml`** builds it from the signed tag on a GitHub runner, in
  a log anyone can read. It checks the tag's signature, that CI passed on
  `main` for that commit, the tests and `govulncheck`, and leaves a draft that
  only maintainers can see. The checks run in jobs of their own that can only
  read; the job that can write runs no other program. It cannot sign: GitHub
  holds no release key.
- **`scripts/release.ps1`** runs on the maintainer's machine, which holds the
  key. It checks the tag again, downloads the draft and requires exactly the
  release's files with their listed hashes. It then rebuilds the tag there and
  requires the same bytes, and a `BUILD` that names this tag, this commit and
  the tag's own build script. Only then it signs `SHA256SUMS` and checks the
  signature with `.allowed_signers`.

A signature says who made a release, not that its files come from the source.
With a build that cannot sign and a signer that signs only what it rebuilt
itself, a compromise of GitHub alone yields no release. The maintainer's
machine is different, and this promises nothing against it: it holds the key
that signs commits and tags, a `gh` login that can change the repository, and
the release key behind its passphrase. Whoever controls it while the
passphrase is typed can release what they like; the source would be public and
would rebuild, so it could be seen, but nothing would stop it. After
publication, **Reproduce** rebuilds the release once more in public and checks
the signature as anyone would.

The app has two parties too. The maintainer's machine builds the package from
the signed tag and hands it to the Store, and Reproduce builds the same tag on
GitHub. Both list the hash of every file in the package, and the package goes
to the Store only when the two lists are the same.

## What a server trusts

`mohurd` believes a release list only when `SHA256SUMS.sig` verifies with
denyfirst's release key, which it carries compiled in. The same key is in
[.allowed_signers](../.allowed_signers), so anyone can check a release with
`ssh-keygen` alone. The key lives on the maintainer's release machine, not in
GitHub: whoever takes the GitHub account cannot sign a release.

`sudo mohurd upgrade` installs a file only if its hash is on a verified list,
and only a version newer than the one running: the latest, straight from any
older one. Nothing goes back: a server's data refuses a release older than
the newest that opened it. So a broken release is mended by the next number,
never by going back, and every release must open what any older one wrote.

A signature says who made a release, not that it is the newest. Whoever holds
the GitHub account could name an older release as the latest, and its list
would verify. So the server remembers the newest release a verified list has
named, says on the Server page when GitHub names an older one, and never calls
what GitHub names more than that.

The release key signs denyfirst's other products too, until now with the same
purpose, `file`. What tells their lists apart is the names on them: a server
reads a list only when it names `mohurd_vX.Y.Z_linux_...`, and the install
lines require this release's program and `install.sh` on lines of their own.

### The change to a purpose of our own

Every release after v0.3.0 is signed for `mohur-release@denyfirst.dev`, so a
list says by its signature alone which product it is for. It takes two
releases, because servers up to v0.2.0 take only `file`:

1. **v0.3.0, or a release before it, is still signed for `file`.** Its servers
   know both, and take a release after v0.3.0 only in the new purpose.
2. **Once v0.3.0 is out, and before the release after it,** a pull request
   writes `mohur-release@denyfirst.dev` in place of `file` in `release.ps1`,
   `release-verify.sh`, `.allowed_signers`, the install lines and this page. A
   test names each place that still differs, and `release.ps1` refuses to sign
   a release after v0.3.0 until then. That release's notes say that a server
   older than v0.3.0 no longer sees updates and warns that the list does not
   verify, and how to upgrade it by hand, straight to the latest: the install
   lines without the last one, and then `sudo sh install.sh --binary=...`, as
   [INSTALL.md](INSTALL.md) says under Updates.

## Before the first time

- **The release key**, `%USERPROFILE%\.ssh\id_ed25519_denyfirst_release`, the
  one Porch's releases are signed with. Its public half is in
  `.allowed_signers`. It is never a GitHub secret, and signs nothing but
  `SHA256SUMS`. It has a passphrase and is never added to `ssh-agent`: any
  program that runs as the same user could sign with a key loaded there.
- **`gh`**, signed in as someone who can edit releases.
- **Go** on `PATH`. The rebuild fetches the Go that `go.mod` names.
- **A way to run the script.** Windows refuses script files by default. Run it
  in a child process, as below, instead of changing the machine's policy.
- **The settings** at the end of this page.

## The dry run

Once before the first release, and after any change to `release.ps1`,
`release-build.ps1`, `signed.ps1`, `release-ready.ps1` or
`build-release.yml`, on a tag that is not a release. A `-rc` tag that was
used stays used: the next dry run takes the next free number in every line.

```powershell
git checkout main
git pull
gh workflow run security-watch.yml
if ("$(git -c 'alias.checks=!sh scripts/main-checks.sh' checks HEAD)" -ceq 'green') {
git tag -s v0.1.0-rc1 -m "Dry run of the release procedure. Not a release."
} else { Write-Host 'STOP: a check on main is not green, or gave no answer; no tag was made' }
if ("$(git remote get-url --push --all origin)" -notmatch '^(https://github\.com/|git@github\.com:|ssh://git@github\.com/)denyfirst/mohur(\.git)?$') {
Write-Host "STOP: this is not mohur's repository; nothing was pushed. Take the tag away here: git tag -d v0.1.0-rc1"
} elseif ("$(git ls-remote origin refs/heads/main)" -cne "$(git rev-parse 'v0.1.0-rc1^{commit}')`trefs/heads/main") {
Write-Host "STOP: v0.1.0-rc1 is not on the commit GitHub's main is on; nothing was pushed. Take the tag away here: git tag -d v0.1.0-rc1"
} elseif ("$(git -c 'alias.checks=!sh scripts/main-checks.sh' checks v0.1.0-rc1 now)" -cne 'green') {
Write-Host "STOP: a check on the commit of v0.1.0-rc1 is not green, or gave no answer; nothing was pushed. If one was only still running, paste this statement again once it has ended. Otherwise take the tag away here: git tag -d v0.1.0-rc1"
} else { git push origin v0.1.0-rc1 }
do { Start-Sleep 5; $id = gh run list --workflow=build-release.yml --limit 1 --branch v0.1.0-rc1 --json databaseId --jq '.[].databaseId' } until ($id)
gh run watch $id
git worktree add --detach ..\mohur-release v0.1.0-rc1
Set-Location ..\mohur-release
powershell.exe -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Tag v0.1.0-rc1
```

It is the release's own procedure, the look at the checks on `main` too: "The
release" below says what a `STOP` there means. After one, end the wait for a
build with Ctrl+C: there will be none.

It has to end with `Signed`. Stop there: do not upload or publish. Delete the
draft, without `--cleanup-tag`, and the folder: left there, it makes the next
`git worktree add` fail, and the window goes into the old tag's folder.

```powershell
gh release delete v0.1.0-rc1 --yes
Set-Location ..\mohur
git worktree remove ..\mohur-release
```

Tags cannot be deleted or moved here, so the `-rc1` tag stays; that is the rule
working. No server takes its files for a release: their names are not a
release's.

## The release

First, the nightly look once more, for what became known today. The statement
that makes the tag waits for it.

```powershell
$was = gh run list --workflow=security-watch.yml --event workflow_dispatch --limit 1 --json databaseId --jq '.[].databaseId'
gh workflow run security-watch.yml
do { Start-Sleep 5; $id = gh run list --workflow=security-watch.yml --event workflow_dispatch --limit 1 --json databaseId --jq '.[].databaseId' } until ($id -and $id -ne $was)
```

Then what is behind: `gh workflow run pinned-versions.yml`, and a minute later
the issue "Pinned versions are behind", if there is one. It stops nothing by
itself, but a release keeps for good what it is built with.

```powershell
git checkout main
git pull

# Nothing of ours may be waiting: a line here that ends in false is a stop.
# build-release.yml refuses such a tag too, but by then the tag exists for
# ever and the cure is the next number. Lines that end in true are from forks:
# anyone can open those, and they stop nothing.
gh pr list --state open --limit 1000 --json number,title,isCrossRepository --jq '.[] | [.number, .title, .isCrossRepository] | @tsv'

git log --oneline -1              # the commit this will release

# No tag while a check on this commit is not green. It waits for what still
# runs, about twenty minutes and forty at most, and names what is red.
if ("$(git -c 'alias.checks=!sh scripts/main-checks.sh' checks HEAD)" -ceq 'green') {
git tag -s v0.1.0 -m "Mohur v0.1.0"
} else { Write-Host 'STOP: a check on main is not green, or gave no answer; no tag was made' }

# Pushed only to this repository, and only on the commit GitHub's main is on:
# a pushed tag stays for ever, one meant for another product once went where
# the window happened to be open, and a commit made on the main here by
# mistake is on no branch of GitHub, which git pull does not say. The checks
# are asked once more, for a tag made by hand after a STOP.
if ("$(git remote get-url --push --all origin)" -notmatch '^(https://github\.com/|git@github\.com:|ssh://git@github\.com/)denyfirst/mohur(\.git)?$') {
Write-Host "STOP: this is not mohur's repository; nothing was pushed. Take the tag away here: git tag -d v0.1.0"
} elseif ("$(git ls-remote origin refs/heads/main)" -cne "$(git rev-parse 'v0.1.0^{commit}')`trefs/heads/main") {
Write-Host "STOP: v0.1.0 is not on the commit GitHub's main is on; nothing was pushed. Take the tag away here: git tag -d v0.1.0"
} elseif ("$(git -c 'alias.checks=!sh scripts/main-checks.sh' checks v0.1.0 now)" -cne 'green') {
Write-Host "STOP: a check on the commit of v0.1.0 is not green, or gave no answer; nothing was pushed. If one was only still running, paste this statement again once it has ended. Otherwise take the tag away here: git tag -d v0.1.0"
} else { git push origin v0.1.0 }
do { Start-Sleep 5; $id = gh run list --workflow=build-release.yml --limit 1 --branch v0.1.0 --json databaseId --jq '.[].databaseId' } until ($id)
gh run watch $id
```

**The tag** is made only when `scripts/main-checks.sh` says `green` for this
commit: CI and CodeQL after the merge, and Security watch. After a `STOP`, the
lines above it name each check that is not green and link to it. Find out why:
if "Known vulnerabilities (main)" is red, repair `main` first and start again
here. A run that failed for a reason outside the code is run again, and the
statement is pasted again: the newest answer counts. Two things do not stop a
tag. When "Known vulnerabilities (release)" is red, the newest release has
something that `main` no longer has: that is a reason for this release, and its
notes say so. And a pinned version that is only behind is no fault of it. CI
runs both statements that make a tag (`scripts/main-checks-test.mjs`).

**The push:** after a `STOP`, end the wait for a build with Ctrl+C. The
statement names GitHub, reads every address a push would go to, asks GitHub,
not the `main` here, which commit `main` is on, and asks about the checks
again, this time without waiting. It guards against a mistake, not against an
attacker. CI runs it from this repository and from others
(`scripts/release-push-test.sh`). Keep the quotes around `"$(...)"` in it:
without them a folder with no address gives PowerShell nothing to compare, and
the push goes on. The `` `t `` in it is the tab that `git ls-remote` prints.

The run can wait in GitHub's queue for several minutes, with one job listed and
no steps. That is no error: do not push the tag again, and do not cancel it.

The workflow builds only a tag that a key in
[.github/commit-signers](../.github/commit-signers) signed, as `main` has that
file, under the tag's own name, on a commit of `main`. It waits until CI has
passed on `main` for exactly that commit, up to 50 minutes, and refuses when
it failed. It does not build while a pull request of this repository waits on
`main`. To build a tag again after a failure, which no longer asks about pull
requests:

```powershell
gh workflow run build-release.yml -f tag=v0.1.0
```

### Sign

In a folder of its own:

```powershell
git worktree add --detach ..\mohur-release v0.1.0
Set-Location ..\mohur-release
powershell.exe -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Tag v0.1.0
```

The checkout has to be the tag with nothing changed or added, and files that
git ignores, or was told to say nothing of, count too, since a build reads
those as well. The folder somebody works in gathers them; a worktree of the
tag holds the tag and nothing else. The script checks the tag first, as the
workflow does; it fetches `main` for its keys and its history, and runs
nothing that `main` holds.

It asks for the key's passphrase only after every check has passed. It must
end with `Good "file" signature for releases@denyfirst.dev` and `Signed`.
Anything else stops it with the reason and signs nothing. Do not work around
it. The signature is at `.work\signed\v0.1.0\SHA256SUMS.sig`. Only
`release.ps1` writes there, and it empties the directory before it starts, so
a signature made for another tag or run cannot be uploaded.

### Publish

In the same folder, write the notes to `.work\NOTES.md` first, in UTF-8
without a byte-order mark: what changed, and what an admin has to do, if
anything. Then paste this block as one:

<!-- scripts/release-publish-test.ps1 runs this block as it is here. -->
```powershell
$dir = '.work\signed\v0.1.0'; $sig = '.work\signed\v0.1.0\SHA256SUMS.sig'; $notes = '.work\NOTES.md'; $got = Join-Path $env:TEMP ('mohur-publish-' + [guid]::NewGuid())
if (-not (Test-Path $notes)) { Write-Host 'STOP: .work\NOTES.md does not exist; nothing was uploaded' } elseif (Test-Path $sig) {
gh release upload v0.1.0 $sig --clobber
gh release edit v0.1.0 --notes-file $notes
$body = (gh release view v0.1.0 --json body --jq .body) -join "`n"
$noted = ($body.Length -gt 0) -and ($body -notmatch 'no signature yet')
gh release download v0.1.0 --dir $got
$mine = @(Get-ChildItem -Force -File $dir | ForEach-Object { $_.Name + ' ' + (Get-FileHash $_.FullName).Hash } | Sort-Object) -join "`n"
$theirs = @(Get-ChildItem -Force -File $got -ErrorAction SilentlyContinue | ForEach-Object { $_.Name + ' ' + (Get-FileHash $_.FullName).Hash } | Sort-Object) -join "`n"
$ok = ($mine -match 'SHA256SUMS\.sig ') -and ($theirs -ceq $mine)
Remove-Item -Recurse -Force $got -ErrorAction SilentlyContinue
if ($ok -and $noted) {
gh release edit v0.1.0 --draft=false
Remove-Item $notes
} elseif (-not $noted) { Write-Host 'STOP: the notes are not on the release; it stays a draft' } else { Write-Host 'STOP: the draft does not hold exactly the files release.ps1 checked and signed; it stays a draft' }
} else { Write-Host "STOP: $sig does not exist, so release.ps1 signed nothing; nothing was uploaded" }
```

The block is one statement. PowerShell reads it to the last brace before it
runs any of it, so a step that fails cannot be followed by the publish. The
release is published only once everything read back from it is, by name and
hash, what `release.ps1` left in `.work\signed\v0.1.0`, the files it checked
and the signature it made, and the notes read back are not the draft's. That
holds only while every `elseif` and `else` sits on the line its brace closes,
as here: pasted into PowerShell, an `if` runs as soon as its brace closes at
the end of a line. Porch learned each of these on a real release. Everything
is compared, not the signature alone, because anyone who can write to the
repository can change a draft until it is published. From then on GitHub
itself keeps the release's files and tag as they are.

### Reproduce

Publishing starts the **Reproduce** workflow. It must pass before anyone is
told about the release:

```powershell
do { Start-Sleep 5; $id = gh run list --workflow=reproduce.yml --limit 1 --branch v0.1.0 --json databaseId --jq '.[].databaseId' } until ($id)
gh run watch $id
```

To run it again: `gh workflow run reproduce.yml -f tag=v0.1.0`.

### The Store package

Only for a release that changes the app, which then has the release's number.
In the same folder, which holds the tag, with the Node.js version that
[ci.yml](../.github/workflows/ci.yml) names:

```powershell
powershell.exe -ExecutionPolicy Bypass -File .\packaging\windows\build.ps1 -Tag v0.1.0
```

It checks the tag as the other scripts do and builds what the tag holds, in an
empty folder: nothing that lies in this one gets in. Only the two scripts that
do so run from here, and it stops when one of them was changed. Every package
is what the lockfiles name, by its hash. It ends with the hash of `FILES`, the
list of every file in the package. Reproduce built the same commit and printed
the hash of its own list. Compare them:

```powershell
$mine = 'SHA-256 of FILES: ' + (Get-FileHash .work\store\v0.1.0\FILES).Hash.ToLower()
$theirs = @(gh run view $id --log | Select-String 'SHA-256 of FILES: [0-9a-f]{64}' | ForEach-Object { $_.Matches[0].Value } | Select-Object -Unique) -join ', '
if ($mine -ceq $theirs) { 'The same files as on GitHub.' } else { Write-Host "STOP: not the same files, do not submit. Here: $mine. On GitHub: $theirs" }
```

After a `STOP`, look at the two lists for the files that differ: the run's
summary shows GitHub's. Until somebody knows why, nothing goes to the Store.

Then submit the `.appx` from `.work\store\v0.1.0` in Partner Center, before the
folder is removed. Its version is the app's, with a fourth `.0`: `0.1.0.0` for
app `0.1.0`. The Store signs it.

### Afterwards

Remove the folder. "Permission denied" means that a window is still open in it.

```powershell
Set-Location ..\mohur
git worktree remove ..\mohur-release
```

1. Look at the release as a stranger would, in an empty folder that is deleted
   after: the signature and every file against the list, as
   [INSTALL.md](INSTALL.md) checks them, `BUILD`'s tag and commit, the tag's
   own signature, both workflow runs, and the notes on the page. If something
   is wrong, make the next number: a published release and its tag never
   change.
2. On test servers: the install lines in [INSTALL.md](INSTALL.md), with `V`
   set, install it on a new server. On one that runs the release before, the
   Server page's **Check now** shows it, and `sudo mohurd upgrade` installs it
   and restarts the service. On one that runs the oldest release still in
   use, it does the same straight from there.

## Between releases

**Security watch** (`security-watch.yml`) reads `main` and the newest release
every night: the server's code, its modules and its Go with `govulncheck`, the
app's packages with `npm audit`. CI asks the same, but only when something is
pushed, and what is published a week later would find nobody. A release keeps
what it was built with, so an update on `main` repairs none.

A red run opens the issue of **Main checks**, below. In the server, what counts
is what its code can reach. In the app it is anything known for `main`, and
what is high or critical for the release, since only the next release can
repair that. The rest is only printed.

To read another release, on Linux, with Go, npm and the `govulncheck` that
[security-watch.yml](../.github/workflows/security-watch.yml) names:
`GITHUB_REPOSITORY=denyfirst/mohur sh scripts/vulnerabilities.sh release v0.1.0`.

**Pinned versions** (`pinned-versions.yml`) compares every version this
repository pins with the newest one, once a week: Go and its modules, the
tools and the Node.js of CI, and the npm packages of the app and of what packs
it. Security watch knows only published faults: on 24 December 2026 it found
nothing in an Electron five weeks and four minor versions old. What is behind
stands in one issue, which changes with the list and closes by itself. The job
can write issues and nothing else. A red run means that a pin could not be
read or an answer did not come, and leaves the issue as it is.

It does not see a new major version of a Go module, which is another module to
Go, or of a package that is only overridden; nor the runners' versions and the
Windows tools electron-builder brings. Those move by hand.

**Main checks** (`main-checks.yml`) says when a check on `main` is not green.
A pull request waits for its checks; nobody waits for those that run on `main`
after the merge, or by a schedule. On 26 December 2026 CI was red there, and it
was seen only because somebody looked. Each time CI, Security watch or Pinned
versions ends on `main`, it reads the newest answer of every job of theirs and
of CodeQL's, and keeps one issue open, "A check on main is not green", while
one is not: failed, cut off, switched off, or silent for nine days. The issue
names the check and links to it, and says nothing of what was found, because
it is public. A comment comes only when what is red has changed, so a mail
means news. It closes by itself.

GitHub stops every schedule after 60 days without a change in the repository,
and then nothing starts this one either: `gh workflow enable` with the file's
name starts each again. The look before a tag finds it all the same.

## What each step is for

| Step | What it establishes |
|---|---|
| Security watch | Nothing is known today against what `main` builds |
| The look before the tag | CI, CodeQL and Security watch passed on `main` for the commit that is tagged |
| Signed tag | Which commit is released, and by whom: `signed.ps1` checks it in both workflows and on the maintainer's machine |
| `build-release.yml` | The files come from that commit, built in a log anyone can read; the commit is on `main` and passed CI there, nothing of ours waited to be merged, the tests pass and no vulnerability is known |
| `BUILD` | Which commit, Go, build script and workflow run made the files; the signature covers it |
| `release.ps1` | It runs only the tag's own files, from a checkout with nothing changed, added or hidden; the draft holds exactly the release's files, and the maintainer's machine builds the same bytes from the tag |
| The publish block | What becomes public is what `release.ps1` checked and signed |
| The signature | The list of hashes came from the key in `.allowed_signers` |
| Reproduce | Someone other than the maintainer rebuilds the same bytes, and the published release is signed |
| `build.ps1` and the comparison | The package for the Store holds what the tag and its lockfiles name, and GitHub built the same files |

No one of these is enough alone.

## Repository settings this depends on

- **Merge commits only,** and no auto-merge. A rebase cannot keep a commit
  signature. A merged branch is deleted.
- **`main` takes signed commits only,** through pull requests whose required
  checks passed on top of the latest `main`, also from administrators; it
  cannot be deleted or pushed over. GitHub's own check takes any key an account
  has registered; `signed.ps1` in CI takes only ours. Required is every check
  that runs on each pull request: "Commits signed by our keys", "Build and
  test", "Static and vulnerability analysis", "Release build on Linux", "Same
  release bytes on Windows", "Windows package", "Install on Linux", "Install on
  Linux arm64" and "CodeQL". A new job in CI is added here and there: one that
  is not required can fail and be merged all the same. Each names who reports it, GitHub
  Actions, and code scanning for "CodeQL": with any source, whoever can write
  here could report a check as passed.
- **Actions:** only selected ones may run, each pinned to a full commit; there
  are none here. The workflow token reads by default and cannot approve a pull
  request, and a workflow from an outside contributor's fork waits for
  approval. Secret scanning and push protection are on.
- **Tags cannot be deleted or moved,** by anyone: the ruleset "Immutable
  release tags" covers `refs/tags/v*` and has no bypass. Otherwise a signature
  over a tag says nothing about what was released.
- **Only administrators create release tags:** the ruleset "Only admins create
  release tags", over the same names. On a pushed tag GitHub runs the workflow
  file of the tag itself, so whoever can push one can bring a workflow without
  our checks; those catch our own mistakes, and this ruleset stops others. It
  is a ruleset of its own because a bypass applies to every rule in its
  ruleset: together, an administrator could move a release tag too.
- **Releases are immutable** from the moment they are published: GitHub keeps
  their files and tag as they were. A draft can still be changed.
- **Private vulnerability reporting is on;** [SECURITY.md](../SECURITY.md)
  points to it.

## The app and the server together

The Store can take a few days to certify an app update. A server release must
therefore keep working with the app version before it, and a release that
needs a newer app says so in its notes.

The app's version is `version` in `client/package.json`; the app gives it to
its server when it joins and signs in. A release that changes the app raises
it to the release's own number before the tag, so the People page and the
Store package tell the new app from the old; a release that leaves the app
alone leaves it. A server refuses apps older than
`OldestApp` in `internal/server/apps.go`, and asks them to update. Raise it
only in a server release that needs the newer app, and only once people can
get that app: from the Store once Mohur is listed there, and until then from
the release's tag, so it can rise in the release that brings the app.
