<#
.SYNOPSIS
  Checks the draft release that build-release.yml built, rebuilds it here, and
  signs it.

.DESCRIPTION
  A release is made by two parties, as Porch's is. build-release.yml builds it
  from the signed tag on a GitHub runner, in a public log, and leaves a draft;
  it cannot sign. This script runs on the maintainer's machine, which holds
  the release key, from a checkout of the tag:

    1. it requires the checkout to be the tag with nothing changed or added,
       files that git ignores among them, and the tag to be signed by a key
       main trusts, under its own name, on main (scripts/signed.ps1).
       Everything it runs comes from the tag; main is only read, for its keys
       and its history;
    2. it downloads the draft and requires exactly the release's files, each
       with the hash SHA256SUMS gives;
    3. it rebuilds the tag here with scripts/release-build.ps1, which looks at
       the checkout once more, and requires the same SHA256SUMS, byte for
       byte, and a BUILD that names this tag, this commit, this Go and the
       tag's own build script;
    4. only then it signs SHA256SUMS, which asks for the key's passphrase, and
       checks the signature with .allowed_signers as a server would.

  Anything else stops it with the reason, and nothing is signed. It uploads
  and publishes nothing; docs/RELEASING.md has the block that does.

  The signature is written to .work\signed\<tag>\SHA256SUMS.sig, and that
  directory is emptied before anything can stop this script, so the only
  signature the upload can find there is one this run made for this tag.

.EXAMPLE
  git worktree add --detach ..\mohur-release v0.1.0
  Set-Location ..\mohur-release
  powershell.exe -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Tag v0.1.0

  In a folder of its own, because the one somebody works in gathers files that
  git ignores, and this refuses them. Windows refuses to run a script file by
  default; the child process above may, and changes nothing outside itself.
#>
param(
  [Parameter(Mandatory)][ValidatePattern('(?-i)\Av[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(-rc[0-9]{1,3})?\z')][string]$Tag,
  [string]$SigningKey = "$env:USERPROFILE\.ssh\id_ed25519_denyfirst_release",
  # The signers the signature is checked against; this checkout's by default.
  [string]$AllowedSigners = '',
  # What holds main; by default it is fetched from origin.
  [string]$Main = ''
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
# What the signature is for: a list signed for anything else is none that a
# server or the install lines take. Fixed, not a parameter. Every server up to
# v0.2.0 takes only "file"; those after it take a release after LastShared only
# when it is signed for mohur-release@denyfirst.dev (internal/updates). So this
# line, and the other places a test holds it equal to, change once LastShared
# is out, and not before.
$Namespace = 'file'
$LastShared = [version]'0.3.0'
# cmd, used below, looks for a program in the current folder before PATH, and
# the current folder is the checkout.
$env:NoDefaultCurrentDirectoryInExePath = '1'

# Runs a program whose messages on stderr are not failures; its exit code is.
# Windows PowerShell would otherwise stop on the first such line.
function Invoke-Program([scriptblock]$Run) {
  $saved = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { & $Run } finally { $ErrorActionPreference = $saved }
}

# Checks a signature as a server does: ssh-keygen reads the list on stdin, and
# must get its bytes unchanged, so the shell opens the file as its stdin.
# PowerShell's own ways change them: a pipe re-encodes, Start-Process
# -RedirectStandardInput does on Linux, and on a UTF-8 console Windows
# PowerShell writes a byte-order mark into any stdin it opens.
function Test-ReleaseSignature([string]$signers, [string]$list) {
  if ([Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT) {
    Invoke-Program { cmd /c "ssh-keygen -Y verify -f `"$signers`" -I releases@denyfirst.dev -n $Namespace -s `"$list.sig`" < `"$list`"" } | Out-Host
  } else {
    Invoke-Program { sh -c "ssh-keygen -Y verify -f '$signers' -I releases@denyfirst.dev -n $Namespace -s '$list.sig' < '$list'" } | Out-Host
  }
  return ($LASTEXITCODE -eq 0)
}

# What this checkout holds besides HEAD, or otherwise than it. The question is
# asked with a list of files made anew from HEAD: git's own can be told to pass
# over a change (update-index --assume-unchanged, --skip-worktree, a sparse
# checkout, a program that answers for the disk), and says nothing of it.
function Get-Changes {
  $index = Join-Path ([IO.Path]::GetTempPath()) "mohur-index-$([guid]::NewGuid())"
  $before = $env:GIT_INDEX_FILE
  $env:GIT_INDEX_FILE = $index
  try {
    git read-tree HEAD
    if (-not $LASTEXITCODE) { git -c core.fsmonitor=false status --porcelain --untracked-files=all --ignored=matching }
  } finally {
    Set-Item Env:GIT_INDEX_FILE $before
    Remove-Item -Force $index -ErrorAction SilentlyContinue
  }
}

# A file's bytes, one character each, so that nothing in it is lost or hidden:
# read as text, a byte-order mark in front would vanish.
function Read-Bytes([string]$path) { [Text.Encoding]::GetEncoding(28591).GetString([IO.File]::ReadAllBytes($path)) }

try {
  $signed = Join-Path $root '.work/signed'
  if (Test-Path $signed) { Remove-Item -Recurse -Force $signed }
  $dist = Join-Path $signed $Tag
  $sums = Join-Path $dist 'SHA256SUMS'
  if (-not $AllowedSigners) { $AllowedSigners = Join-Path $root '.allowed_signers' }
  if (-not (Test-Path $SigningKey)) { throw "There is no signing key at $SigningKey. Nothing was signed." }
  if ((([version]($Tag -replace '^v|-rc[0-9]+$')) -gt $LastShared) -ne ($Namespace -cne 'file')) {
    throw "No server would take $Tag signed for `"$Namespace`": releases up to v$LastShared are signed for `"file`", and those after it for mohur-release@denyfirst.dev. Nothing was signed."
  }

  # The rebuild is of what is checked out, so that has to be the tag.
  $tagged = Invoke-Program { git rev-parse -q --verify "refs/tags/$Tag^{commit}" }
  if ($LASTEXITCODE -or -not $tagged) { throw "There is no tag $Tag here. Fetch it: git fetch origin tag $Tag. Nothing was signed." }
  $head = Invoke-Program { git rev-parse HEAD }
  if ($head -ne $tagged) { throw "HEAD is $head, but $Tag is $tagged. Check out the tag first: git checkout $Tag. Nothing was signed." }

  # Everything below runs from this checkout, and the build compiles a file
  # nobody committed as readily as one somebody did, whether git shows it or
  # was told to ignore it. Only .work, where this writes, may lie here. Until
  # this has passed, no other file of the checkout runs.
  $changes = @(Invoke-Program { Get-Changes })
  if ($LASTEXITCODE) { throw 'git could not say whether the checkout has changes. Nothing was signed.' }
  $changes = @($changes | Where-Object { $_ -cne '!! .work/' })
  if ($changes.Count) { throw "The checkout of $Tag has changes: $($changes -join ', '). It has to hold the tag and nothing else; a line with !! is a file git ignores. Sign in a folder of its own, as docs/RELEASING.md says. Nothing was signed." }
  if (-not $Main) {
    $Main = 'refs/remotes/origin/main'
    Invoke-Program { git fetch -q --no-tags origin "+refs/heads/main:$Main" }
    if ($LASTEXITCODE) { throw 'Fetching main failed, usually a dropped connection. Run this again. Nothing was signed.' }
  }
  try { & (Join-Path $PSScriptRoot 'signed.ps1') -Tag $Tag -Main $Main } catch { throw "$_ Nothing was signed." }

  # ── The draft ───────────────────────────────────────────────────────────
  Write-Host "Downloading the draft release $Tag" -ForegroundColor Cyan
  $draft = Invoke-Program { gh release view $Tag --json isDraft --jq .isDraft }
  if ($LASTEXITCODE) { throw "There is no release $Tag on GitHub. Wait for build-release.yml, or start it: gh workflow run build-release.yml -f tag=$Tag. Nothing was signed." }
  if ("$draft".Trim() -ne 'true') { throw "$Tag is already published. Only a draft is signed here. Nothing was signed." }
  New-Item -ItemType Directory -Force $dist | Out-Null
  Invoke-Program { gh release download $Tag --dir $dist --clobber }
  if ($LASTEXITCODE) { throw "Downloading the draft $Tag failed, usually a dropped connection. Run this again. Nothing was signed." }
  if (Test-Path "$sums.sig") {
    Write-Warning 'The draft already carries a signature; this run signs it anew.'
    Remove-Item -Force "$sums.sig"
  }

  # Exactly the release's files: one not on the list would reach people
  # unchecked, and a missing one is not a release.
  $expected = @('SHA256SUMS', 'BUILD', 'install.sh', "mohurd_${Tag}_linux_amd64", "mohurd_${Tag}_linux_arm64")
  $present = @(Get-ChildItem $dist -File | ForEach-Object { $_.Name })
  $extra = @($present | Where-Object { $expected -notcontains $_ })
  $missing = @($expected | Where-Object { $present -notcontains $_ })
  if ($extra.Count -or $missing.Count) {
    throw "The draft does not hold the release's files. Not expected: $($extra -join ', '). Missing: $($missing -join ', '). Nothing was signed."
  }

  Write-Host 'Checking every file against SHA256SUMS' -ForegroundColor Cyan
  $listed = @{}
  foreach ($line in [IO.File]::ReadAllText($sums).Split("`n")) {
    if ($line -match '^([0-9a-f]{64})  (\S+)$') { $listed[$Matches[2]] = $Matches[1] }
  }
  foreach ($name in $expected) {
    if ($name -eq 'SHA256SUMS') { continue }
    $have = (Get-FileHash -Algorithm SHA256 (Join-Path $dist $name)).Hash.ToLower()
    if (-not $listed.ContainsKey($name) -or $listed[$name] -ne $have) {
      throw "$name does not have the hash SHA256SUMS gives it. Nothing was signed."
    }
  }

  # ── The same bytes here ─────────────────────────────────────────────────
  # The list fixes every file's bytes, so the same list means the same files.
  Write-Host "Rebuilding $Tag here" -ForegroundColor Cyan
  $build = Join-Path $root ".work/release/$Tag"
  if (Test-Path $build) { Remove-Item -Recurse -Force $build }
  try { & (Join-Path $PSScriptRoot 'release-build.ps1') -Version $Tag } catch { throw "$_ Nothing was signed." }

  # How the draft was built: from this commit, with this Go, by the tag's own
  # script, as here, and then three lines about the runner, which nothing here
  # can check and which hold nothing else. First, because a difference in it
  # explains one in the files.
  $record = Read-Bytes (Join-Path $dist 'BUILD')
  $ours = Read-Bytes (Join-Path $build 'BUILD')
  if (-not $record.StartsWith($ours, [StringComparison]::Ordinal)) {
    $have = @($record.Split("`n") | ForEach-Object { $_ -replace '[^ -~]', '?' })
    $differ = @($ours.TrimEnd("`n").Split("`n") | Where-Object { $have -cnotcontains $_ } | ForEach-Object { ($_ -split ' ')[0] })
    if (-not $differ.Count) { $differ = @('the order of its lines, or bytes around them') }
    throw "The draft's BUILD is not of $Tag as it is built here. Different: $($differ -join ', '). Nothing was signed."
  }
  if ($record.Substring($ours.Length) -cnotmatch '\Agoroot /[A-Za-z0-9/@._-]+\nrunner Linux [A-Z0-9]+\nworkflow [0-9]{1,20}\n\z') {
    throw "The draft's BUILD holds something other than what the workflow writes. Nothing was signed."
  }
  $record.TrimEnd("`n").Split("`n") | ForEach-Object { Write-Host "  $_" -ForegroundColor DarkGray }

  # The list this build wrote and a line for the draft's BUILD, and not a byte
  # more or less, because the bytes are what is signed: a list whose first line
  # sha256sum cannot read, for a byte-order mark, leaves that file unchecked.
  $list = Read-Bytes $sums
  $want = (Get-FileHash -Algorithm SHA256 (Join-Path $dist 'BUILD')).Hash.ToLower() + "  BUILD`n" + (Read-Bytes (Join-Path $build 'SHA256SUMS'))
  if ($list -cne $want) {
    $differ = @(Compare-Object @($list.Split("`n")) @($want.Split("`n")) -CaseSensitive |
        Where-Object { $_.SideIndicator -eq '<=' } | ForEach-Object { ($_.InputObject -split '  ')[-1] -replace '[^ -~]', '?' })
    if (-not $differ.Count) { $differ = @('the order of the lines, or one that is missing') }
    throw "The draft is not what $Tag builds here. Different: $($differ -join ', '). Nothing was signed."
  }
  Write-Host '  the same bytes' -ForegroundColor DarkGray

  # ── Sign ────────────────────────────────────────────────────────────────
  # Called directly, so it asks for the passphrase on this console.
  Write-Host 'Signing SHA256SUMS' -ForegroundColor Cyan
  $ErrorActionPreference = 'Continue'
  ssh-keygen -Y sign -f $SigningKey -n $Namespace $sums
  $code = $LASTEXITCODE
  $ErrorActionPreference = 'Stop'
  if ($code -or -not (Test-Path "$sums.sig")) {
    Remove-Item -Force "$sums.sig" -ErrorAction SilentlyContinue
    throw 'Signing failed. Nothing was signed.'
  }

  Write-Host 'Checking the signature with .allowed_signers' -ForegroundColor Cyan
  if (-not (Test-ReleaseSignature $AllowedSigners $sums)) {
    Remove-Item -Force "$sums.sig"
    throw 'The signature does not verify with .allowed_signers. It was removed, so there is nothing to upload.'
  }

  Write-Host "`nSigned: .work\signed\$Tag\SHA256SUMS.sig" -ForegroundColor Green
  Write-Host 'Next: the notes, then the publish block in docs/RELEASING.md.' -ForegroundColor Green
} finally {
  Pop-Location
}
