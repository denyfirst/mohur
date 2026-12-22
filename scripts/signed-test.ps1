# Shows that signed.ps1 takes a tag, or a pull request's commits, only when a
# key that main trusts signed them, and refuses each way they can be wrong.
# Everything happens in a throwaway repository with throwaway keys.
# It runs in Windows PowerShell and in PowerShell on Linux; CI runs it on both.
#
#   ./scripts/signed-test.ps1
$ErrorActionPreference = 'Stop'
$signed = Join-Path $PSScriptRoot 'signed.ps1'
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('mohur-signed-' + [guid]::NewGuid())
$repo = Join-Path $tmp 'repo'
$arabic = 'v0.1.' + [char]0x0661

# None of the machine's git settings, its signing key among them. A signature
# of another kind is judged by a program that finds every one good.
$saved = @{}
$settings = @{ GIT_CONFIG_NOSYSTEM = '1'; GIT_CONFIG_GLOBAL = "$tmp/gitconfig"
  GIT_AUTHOR_NAME = 'test'; GIT_AUTHOR_EMAIL = 'test@example.invalid'; GIT_COMMITTER_NAME = 'test'; GIT_COMMITTER_EMAIL = 'test@example.invalid' }
foreach ($k in $settings.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k); [Environment]::SetEnvironmentVariable($k, $settings[$k]) }

function Invoke-Git {
  $was = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { $said = @(& git @args 2>&1 | ForEach-Object { "$_" }) } finally { $ErrorActionPreference = $was }
  if ($LASTEXITCODE) { throw "git $args failed: $said" }
  return $said
}
function New-Key([string]$name) {
  $p = Start-Process ssh-keygen -NoNewWindow -Wait -PassThru -ArgumentList "-q -t ed25519 -N `"`" -C test -f `"$tmp/$name`""
  if ($p.ExitCode) { throw "ssh-keygen could not make $name" }
}
function Write-Lf([string]$path, [string]$text) { [IO.File]::WriteAllText($path, $text) }
function Get-Line([string]$name, [string]$options = 'namespaces="git" ') { 'test@example.invalid ' + $options + (Get-Content "$tmp/$name.pub") + "`n" }
# Commits what is there, signed with a key, or with none.
function Add-Commit([string]$message, [string]$key = 'ours') {
  Invoke-Git add -A | Out-Null
  if ($key) { Invoke-Git -c "user.signingkey=$tmp/$key" commit -q --allow-empty -S -m $message | Out-Null }
  else { Invoke-Git commit -q --allow-empty -m $message | Out-Null }
}
function Set-Signers([string]$text) { Write-Lf "$repo/.github/commit-signers" $text }
function Add-Tag([string]$name, [string]$at = 'HEAD', [string]$key = 'ours') { Invoke-Git -c "user.signingkey=$tmp/$key" tag -s -m "test $name" $name $at | Out-Null }
# Puts a tag object of our own making at a name.
function Set-TagObject([string]$name, [string]$text) {
  Write-Lf "$tmp/object" $text
  Invoke-Git update-ref "refs/tags/$name" "$(Invoke-Git hash-object -t tag -w "$tmp/object")" | Out-Null
}

$script:failed = 0
# Runs signed.ps1 and holds its answer against the reason it should give, ''
# for none.
function Test-Case([string]$why, [string]$refuse, [hashtable]$with) {
  try { & $signed @with 6>$null | Out-Null; $said = '' } catch { $said = "$_" }
  if ($refuse -and -not $said) { $wrong = 'it was taken' }
  elseif (-not $refuse -and $said) { $wrong = $said }
  elseif ($refuse -and -not $said.Contains($refuse)) { $wrong = "refused for another reason: $said" }
  else { $wrong = '' }
  if ($wrong) { Write-Host "WRONG ${why}: $wrong" -ForegroundColor Red; $script:failed++ } else { Write-Host "ok    $why" -ForegroundColor Green }
}

New-Item -ItemType Directory $tmp | Out-Null
Write-Lf "$tmp/anything-goes" "#!/bin/sh`ncat > /dev/null`necho '[GNUPG:] NEWSIG'`necho '[GNUPG:] GOODSIG 0123456789ABCDEF test'`necho '[GNUPG:] VALIDSIG 0123456789ABCDEF0123456789ABCDEF01234567 2026-01-01 0 0 4 0 1 10 00 0123456789ABCDEF0123456789ABCDEF01234567'`necho '[GNUPG:] TRUST_ULTIMATE 0 pgp'`necho 'gpg: Good signature' >&2`n"
if ($env:OS -ne 'Windows_NT') { & chmod +x "$tmp/anything-goes" }
Write-Lf "$tmp/gitconfig" "[gpg]`n`tformat = ssh`n`tprogram = $($tmp.Replace('\', '/'))/anything-goes`n[init]`n`tdefaultBranch = main`n[advice]`n`tdetachedHead = false`n"
try {
  Push-Location $tmp
  foreach ($k in 'ours', 'second', 'stranger') { New-Key $k }
  Invoke-Git init -q repo | Out-Null
  Set-Location $repo
  New-Item -ItemType Directory .github | Out-Null
  Set-Signers "# test`n$(Get-Line ours)"
  Add-Commit 'first'
  Add-Commit 'second'

  # ── Tags ──
  Add-Tag v0.1.0
  Add-Tag v0.2.0-rc1
  Add-Commit 'after the tags'
  $main = @{ Main = 'refs/heads/main' }
  Test-Case 'a release tag signed by our key, on main' '' (@{ Tag = 'v0.1.0' } + $main)
  Test-Case 'a candidate' '' (@{ Tag = 'v0.2.0-rc1' } + $main)
  foreach ($name in '', 'v0.1', 'V0.1.0', ' v0.1.0', "v0.1.0`n", "v0.1.0`nv0.1.0", 'v0.1.0 ', 'v0.1.0-rc', 'v0.1.0-RC1', '--help', 'v0.1.0/../x', 'v12345.0.0', $arabic) {
    Test-Case "the name '$($name.Replace("`n", '\n'))'" 'is named vX.Y.Z' (@{ Tag = $name } + $main)
  }
  Test-Case 'no such tag' 'there is no tag v9.9.9' (@{ Tag = 'v9.9.9' } + $main)
  Invoke-Git tag v0.3.0 | Out-Null
  Test-Case 'a tag that is only a name' 'is not an annotated tag' (@{ Tag = 'v0.3.0' } + $main)
  Invoke-Git tag -a -m 'no signature' v0.3.1 | Out-Null
  Test-Case 'an annotated tag without a signature' 'has no SSH signature' (@{ Tag = 'v0.3.1' } + $main)
  Add-Tag v0.3.2 HEAD stranger
  Test-Case "a stranger's tag" "is not signed by a key in main's" (@{ Tag = 'v0.3.2' } + $main)
  Invoke-Git update-ref refs/tags/v0.3.3 refs/tags/v0.1.0 | Out-Null
  Test-Case 'a tag signed for another release' 'made under another name: tag v0.1.0' (@{ Tag = 'v0.3.3' } + $main)
  $good = (Invoke-Git cat-file tag refs/tags/v0.1.0) -join "`n"
  Set-TagObject v0.3.4 ($good.Replace('tag v0.1.0', 'tag v0.3.4') + "`n")
  Test-Case 'a tag renamed after signing' "is not signed by a key in main's" (@{ Tag = 'v0.3.4' } + $main)
  Set-TagObject v0.3.5 (($good.Replace('tag v0.1.0', 'tag v0.3.5') -replace '(?s)-----BEGIN SSH.*', '') + "-----BEGIN PGP SIGNATURE-----`n`naaaa`n-----END PGP SIGNATURE-----`n")
  Test-Case 'another kind of signature' 'has no SSH signature' (@{ Tag = 'v0.3.5' } + $main)
  Add-Tag v0.3.6 'refs/tags/v0.1.0'
  Test-Case 'a tag of a tag' 'is not a tag of a commit' (@{ Tag = 'v0.3.6' } + $main)

  Invoke-Git switch -q -c side | Out-Null
  Set-Signers "$(Get-Line ours)$(Get-Line stranger)"
  Add-Commit 'a side branch that trusts a stranger'
  Add-Tag v0.4.0
  Add-Tag v0.4.1 HEAD stranger
  Test-Case 'our tag on a side branch' 'which is not on main' (@{ Tag = 'v0.4.0' } + $main)
  Test-Case 'a tag that brings the key it is signed with' "is not signed by a key in main's" (@{ Tag = 'v0.4.1' } + $main)
  Test-Case 'a main that is not here' 'is no commit here' @{ Tag = 'v0.1.0'; Main = 'refs/remotes/origin/main' }

  # Other lists of keys on main.
  function Test-List([string]$why, [string]$refuse, [string]$list) {
    Invoke-Git switch -q -C other main | Out-Null
    Set-Signers $list
    Add-Commit $why
    Test-Case $why $refuse @{ Tag = 'v0.1.0'; Main = 'refs/heads/other' }
  }
  Test-List 'a list with a second key' '' "$(Get-Line second)$(Get-Line ours)"
  Test-List 'a list of nothing but comments' 'names no key' "# none`n`n"
  Test-List 'our key only for files' "is not signed by a key in main's" (Get-Line ours 'namespaces="file" ')
  Test-List 'our key taken off the list' "is not signed by a key in main's" (Get-Line second)
  Invoke-Git switch -q -C other main | Out-Null
  Remove-Item .github/commit-signers
  Add-Commit 'no list'
  Test-Case 'a main without the list' 'has no .github/commit-signers' @{ Tag = 'v0.1.0'; Main = 'refs/heads/other' }

  # ── Commits ──
  function Test-Commits([string]$why, [string]$refuse, [scriptblock]$make) {
    Invoke-Git switch -q -C change main | Out-Null
    & $make
    Test-Case $why $refuse @{ From = 'refs/heads/main'; To = 'refs/heads/change' }
  }
  Test-Commits 'two commits of ours' '' { Add-Commit 'one'; Add-Commit 'two' }
  Test-Commits 'one commit unsigned, below a signed one' '1 of 2 commits' { Add-Commit 'one' ''; Add-Commit 'two' }
  Test-Commits "a stranger's commit" '1 of 1 commits' { Add-Commit 'one' stranger }
  Test-Commits 'a commit that brings the key it is signed with' '2 of 2 commits' { Set-Signers "$(Get-Line ours)$(Get-Line stranger)"; Add-Commit 'one' stranger; Add-Commit 'two' stranger }
  Test-Commits 'a commit with another kind of signature' '1 of 1 commits' {
    $signature = "gpgsig -----BEGIN PGP SIGNATURE-----`n `n aaaa`n -----END PGP SIGNATURE-----`n"
    $plain = (Invoke-Git cat-file commit main) -join "`n"
    $who = [regex]::Match($plain, '(?m)^author .*$').Value
    Write-Lf "$tmp/object" "tree $(Invoke-Git rev-parse 'main^{tree}')`nparent $(Invoke-Git rev-parse main)`n$who`n$($who.Replace('author', 'committer'))`n$signature`nanother kind`n"
    $made = "$(Invoke-Git hash-object -t commit -w "$tmp/object")"
    Invoke-Git verify-commit $made | Out-Null
    Invoke-Git reset -q --hard $made | Out-Null
  }
  Test-Commits 'nothing to check' 'there is no commit between' { }
  Test-Case 'a head that is not here' 'is no commit here' @{ From = 'refs/heads/main'; To = 'refs/heads/none' }
  if (@(Get-ChildItem ([IO.Path]::GetTempPath()) -Filter 'mohur-signers-*').Count) { Write-Host 'WRONG a list of keys was left behind' -ForegroundColor Red; $script:failed++ }
} finally {
  Pop-Location
  foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
  Remove-Item -Recurse -Force $tmp
}
if ($script:failed) { throw "signed.ps1 answered $($script:failed) case(s) wrongly." }
Write-Host 'signed.ps1 answered every case rightly.'
