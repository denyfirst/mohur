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
       and the tag to be signed by a key main trusts, under its own name, on
       main (scripts/signed.ps1). Everything it runs comes from the tag; main
       is only read, for its keys and its history;
    2. it downloads the draft and requires exactly the release's files, each
       with the hash SHA256SUMS gives;
    3. it rebuilds the tag here with scripts/release-build.ps1 and requires the
       same SHA256SUMS, byte for byte;
    4. only then it signs SHA256SUMS, which asks for the key's passphrase, and
       checks the signature with .allowed_signers as a server would.

  Anything else stops it with the reason, and nothing is signed. It uploads
  and publishes nothing; docs/RELEASING.md has the block that does.

  The signature is written to .work\signed\<tag>\SHA256SUMS.sig, and that
  directory is emptied before anything can stop this script, so the only
  signature the upload can find there is one this run made for this tag.

.EXAMPLE
  git checkout v0.1.0
  powershell.exe -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Tag v0.1.0

  Windows refuses to run a script file by default; the child process above may,
  and changes nothing outside itself.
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
    Invoke-Program { cmd /c "ssh-keygen -Y verify -f `"$signers`" -I releases@denyfirst.dev -n file -s `"$list.sig`" < `"$list`"" } | Out-Host
  } else {
    Invoke-Program { sh -c "ssh-keygen -Y verify -f '$signers' -I releases@denyfirst.dev -n file -s '$list.sig' < '$list'" } | Out-Host
  }
  return ($LASTEXITCODE -eq 0)
}

try {
  $signed = Join-Path $root '.work/signed'
  if (Test-Path $signed) { Remove-Item -Recurse -Force $signed }
  $dist = Join-Path $signed $Tag
  $sums = Join-Path $dist 'SHA256SUMS'
  if (-not $AllowedSigners) { $AllowedSigners = Join-Path $root '.allowed_signers' }
  if (-not (Test-Path $SigningKey)) { throw "There is no signing key at $SigningKey. Nothing was signed." }

  # The rebuild is of what is checked out, so that has to be the tag.
  $tagged = Invoke-Program { git rev-parse -q --verify "refs/tags/$Tag^{commit}" }
  if ($LASTEXITCODE -or -not $tagged) { throw "There is no tag $Tag here. Fetch it: git fetch origin tag $Tag. Nothing was signed." }
  $head = Invoke-Program { git rev-parse HEAD }
  if ($head -ne $tagged) { throw "HEAD is $head, but $Tag is $tagged. Check out the tag first: git checkout $Tag. Nothing was signed." }

  # Everything below runs from this checkout, and the build compiles a file
  # nobody committed as readily as one somebody did.
  $changes = @(Invoke-Program { git status --porcelain --untracked-files=all })
  if ($LASTEXITCODE) { throw 'git could not say whether the checkout has changes. Nothing was signed.' }
  if ($changes.Count) { throw "The checkout of $Tag has changes: $($changes -join ', '). It has to hold the tag and nothing else. Nothing was signed." }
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
  $expected = @('SHA256SUMS', 'install.sh', "mohurd_${Tag}_linux_amd64", "mohurd_${Tag}_linux_arm64")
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
  & (Join-Path $PSScriptRoot 'release-build.ps1') -Version $Tag
  # Compared as bytes, because the bytes are what is signed. Read as text, a
  # byte-order mark in front would vanish, and a signed list whose first line
  # sha256sum cannot read leaves that file unchecked.
  $ourList = Join-Path $build 'SHA256SUMS'
  if ((Get-FileHash -Algorithm SHA256 $ourList).Hash -ne (Get-FileHash -Algorithm SHA256 $sums).Hash) {
    $differ = @(Compare-Object @([IO.File]::ReadAllText($sums).Split("`n")) @([IO.File]::ReadAllText($ourList).Split("`n")) |
        Where-Object { $_.SideIndicator -eq '<=' } | ForEach-Object { ($_.InputObject -split '  ')[-1] })
    if (-not $differ.Count) { $differ = @('bytes around the lines, such as a byte-order mark or line ends') }
    throw "The draft is not what $Tag builds here. Different: $($differ -join ', '). Nothing was signed."
  }
  Write-Host '  the same bytes' -ForegroundColor DarkGray

  # ── Sign ────────────────────────────────────────────────────────────────
  # Called directly, so it asks for the passphrase on this console.
  Write-Host 'Signing SHA256SUMS' -ForegroundColor Cyan
  $ErrorActionPreference = 'Continue'
  ssh-keygen -Y sign -f $SigningKey -n file $sums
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
