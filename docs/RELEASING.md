# Releasing

A release is the server for Linux (`mohurd`, amd64 and arm64), its
`install.sh`, the list of their SHA-256 hashes, and denyfirst's signature of
that list, published on GitHub. The desktop app reaches people through the
Microsoft Store, built from the same tag. Nothing is released without the
maintainers' agreement.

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
  requires the same bytes, and only then signs `SHA256SUMS` and checks the
  signature with `.allowed_signers`.

A signature says who made a release, not that its files come from the source.
With a build that cannot sign and a signer that signs only what it rebuilt
itself, a compromise of either alone yields nothing. After publication,
**Reproduce** rebuilds the release once more in public and checks the
signature as anyone would.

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

The release key signs denyfirst's other products too, with the same purpose,
`file`. What tells their lists apart is the names on them: a server reads a
list only when it names `mohurd_vX.Y.Z_linux_...`, and the install lines
require this release's program and `install.sh` on lines of their own.

## Before the first time

- **The release key**, `%USERPROFILE%\.ssh\id_ed25519_denyfirst_release`, the
  one Porch's releases are signed with. Its public half is in
  `.allowed_signers`. It is never a GitHub secret.
- **`gh`**, signed in as someone who can edit releases.
- **Go** on `PATH`. The rebuild fetches the Go that `go.mod` names.
- **A way to run the script.** Windows refuses script files by default. Run it
  in a child process, as below, instead of changing the machine's policy.

## The dry run

Once before the first release, and after any change to `release.ps1`,
`release-build.ps1`, `signed.ps1`, `release-ready.ps1` or
`build-release.yml`, on a tag that is not a release:

```powershell
git checkout main
git pull
git tag -s v0.1.0-rc1 -m "Dry run of the release procedure. Not a release."
git push origin v0.1.0-rc1
do { Start-Sleep 5; $id = gh run list --workflow=build-release.yml --limit 1 --branch v0.1.0-rc1 --json databaseId --jq '.[].databaseId' } until ($id)
gh run watch $id
git checkout v0.1.0-rc1
powershell.exe -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Tag v0.1.0-rc1
git checkout main
```

Stop there: do not upload or publish. Delete the draft, which keeps the tag:

```powershell
gh release delete v0.1.0-rc1 --yes
```

Tags cannot be deleted or moved here, so the `-rc1` tag stays; that is the rule
working. No server takes its files for a release: their names are not a
release's.

## The release

```powershell
git checkout main
git pull

# Nothing of ours may be waiting: a line here that ends in false is a stop.
# build-release.yml refuses such a tag too, but by then the tag exists for
# ever and the cure is the next number. Lines that end in true are from forks:
# anyone can open those, and they stop nothing.
gh pr list --state open --limit 1000 --json number,title,isCrossRepository --jq '.[] | [.number, .title, .isCrossRepository] | @tsv'

git log --oneline -1              # the commit this will release
git tag -s v0.1.0 -m "Mohur v0.1.0"

# The tag has to be new and on the commit just read. Quoted, or PowerShell
# eats {commit}.
git rev-parse "v0.1.0^{commit}"
git rev-parse main

git push origin v0.1.0
do { Start-Sleep 5; $id = gh run list --workflow=build-release.yml --limit 1 --branch v0.1.0 --json databaseId --jq '.[].databaseId' } until ($id)
gh run watch $id
```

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

```powershell
git checkout v0.1.0
powershell.exe -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Tag v0.1.0
```

The checkout has to be the tag with nothing changed or added. The script checks
the tag first, as the workflow does; it fetches `main` for its keys and its
history, and runs nothing that `main` holds.

It asks for the key's passphrase only after every check has passed. It must
end with `Good "file" signature for releases@denyfirst.dev` and `Signed`.
Anything else stops it with the reason and signs nothing. Do not work around
it. The signature is at `.work\signed\v0.1.0\SHA256SUMS.sig`. Only
`release.ps1` writes there, and it empties the directory before it starts, so
a signature made for another tag or run cannot be uploaded.

### Publish

Write the notes to `.work\NOTES.md` first: what changed, and what an admin
has to do, if anything. Then paste this block as one:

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
repository can change a draft until it is published.

### Reproduce

Publishing starts the **Reproduce** workflow. It must pass before anyone is
told about the release:

```powershell
do { Start-Sleep 5; $id = gh run list --workflow=reproduce.yml --limit 1 --branch v0.1.0 --json databaseId --jq '.[].databaseId' } until ($id)
gh run watch $id
```

To run it again: `gh workflow run reproduce.yml -f tag=v0.1.0`.

### Afterwards

```powershell
git checkout main
```

1. On test servers: the install lines in [INSTALL.md](INSTALL.md), with `V`
   set, install it on a new server. On one that runs the release before, the
   Server page's **Check now** shows it, and `sudo mohurd upgrade` installs it
   and restarts the service. On one that runs the oldest release still in
   use, it does the same straight from there.
2. Build the Store package from the same tag with
   [packaging/windows](../packaging/windows/README.md) and submit it in
   Partner Center. Its version is the app's, with a fourth `.0`: `0.1.0.0`
   for app `0.1.0`.

## What each step is for

| Step | What it establishes |
|---|---|
| Signed tag | Which commit is released, and by whom: `signed.ps1` checks it in both workflows and on the maintainer's machine |
| `build-release.yml` | The files come from that commit, built in a log anyone can read; the commit is on `main` and passed CI there, nothing of ours waited to be merged, the tests pass and no vulnerability is known |
| `release.ps1` | The draft holds exactly the release's files, and the maintainer's machine builds the same bytes from the tag |
| The publish block | What becomes public is what `release.ps1` checked and signed |
| The signature | The list of hashes came from the key in `.allowed_signers` |
| Reproduce | Someone other than the maintainer rebuilds the same bytes, and the published release is signed |

No one of these is enough alone.

## Repository settings this depends on

- **Merge commits only.** A rebase cannot keep a commit signature.
- **`main` takes signed commits only,** through pull requests whose required
  checks passed, also from administrators. GitHub's own check takes any key an
  account has registered; `signed.ps1` in CI takes only ours.
- **Tags cannot be deleted or moved:** the ruleset "Immutable release tags"
  covers `refs/tags/v*`. Otherwise a signature over a tag says nothing about
  what was released.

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
