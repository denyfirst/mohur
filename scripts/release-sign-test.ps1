# Shows that release.ps1 signs a draft only when it holds exactly the files the
# tag builds here, and leaves no signature behind otherwise. GitHub is a
# stand-in, a gh function that serves a directory as the draft, and throwaway
# keys sign. For the run it tags HEAD v9999.0.0-rc0 in this checkout, a commit
# beside HEAD v9999.0.0-rc1, and HEAD v9999.0.0-rc2 by a stranger, a number no
# release has, after the last one signed for "file"; the tags are removed again.
# Main is a stand-in too: a commit after HEAD that trusts the
# throwaway key. It needs a checkout with nothing in it that git ignores but
# .work, as release.ps1 does: a worktree of its own.
# Each stop of release.ps1 has a case here that fails once that stop alone is
# taken out: it is signed then, or refused for another reason.
# It runs in Windows PowerShell and in PowerShell on Linux; CI runs it on both.
#
#   ./scripts/release-sign-test.ps1                    # every case
#   ./scripts/release-sign-test.ps1 -Only good,stale   # some (the sabotage tool)
param([string[]]$Only = @())
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
$tag = 'v9999.0.0-rc0'
$other = 'v9999.0.0-rc1'
$strange = 'v9999.0.0-rc2'
$purpose = 'mohur-release@denyfirst.dev'
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('mohur-sign-' + [guid]::NewGuid())
$release = Join-Path $PSScriptRoot 'release.ps1'
$signedDir = Join-Path $root '.work/signed'
$added = Join-Path $root 'cmd/mohurd/zz_release_sign_test.go'
$hidden = Join-Path $root 'cmd/mohurd/zz_release_sign_test.log'
$global:MohurMark = Join-Path $tmp 'other-ran'
# Files of this checkout that a case changes and hides from git, as they were.
$altered = @{}
# And settings of the shell.
$shell = @{}

function Invoke-Program([scriptblock]$Run) {
  $saved = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { & $Run } finally { $ErrorActionPreference = $saved }
}
function New-Key([string]$path) {
  $p = Start-Process ssh-keygen -NoNewWindow -Wait -PassThru -ArgumentList "-q -t ed25519 -N `"`" -C test -f `"$path`""
  if ($p.ExitCode) { throw "ssh-keygen could not make $path" }
}
# Changes a file of this checkout and tells git to say nothing of it.
function Set-HiddenChange([string]$file, [string]$mark, [string]$text) {
  $path = Join-Path $root $file
  $altered[$file] = [IO.File]::ReadAllBytes($path)
  Invoke-Program { git update-index $mark -- $file }
  Write-Lf $path $text
  if (git status --porcelain -- $file) { throw "git shows the change of $file after $mark, so this tests nothing." }
}
function Restore-Files {
  foreach ($file in @($altered.Keys)) {
    [IO.File]::WriteAllBytes((Join-Path $root $file), $altered[$file])
    foreach ($off in '--no-assume-unchanged', '--no-skip-worktree') { Invoke-Program { git update-index $off -- $file } }
    $altered.Remove($file)
  }
}
function Set-Shell([hashtable]$to) {
  foreach ($k in $to.Keys) { $shell[$k] = [Environment]::GetEnvironmentVariable($k); Set-Item "Env:$k" $to[$k] }
}
function Restore-Shell {
  foreach ($k in @($shell.Keys)) { Set-Item "Env:$k" $shell[$k]; $shell.Remove($k) }
}
function Write-Lf([string]$path, [string]$text) { [IO.File]::WriteAllText($path, $text) }
function Get-Sha([string]$path) { (Get-FileHash -Algorithm SHA256 $path).Hash.ToLower() }
# The shell opens the list as ssh-keygen's stdin, as in release.ps1, so its
# bytes arrive unchanged; checked here on its own.
function Test-Signature([string]$signers, [string]$list) {
  if ([Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT) {
    Invoke-Program { cmd /c "ssh-keygen -Y verify -f `"$signers`" -I releases@denyfirst.dev -n $purpose -s `"$list.sig`" < `"$list`"" } | Out-Host
  } else {
    Invoke-Program { sh -c "ssh-keygen -Y verify -f '$signers' -I releases@denyfirst.dev -n $purpose -s '$list.sig' < '$list'" } | Out-Host
  }
  return ($LASTEXITCODE -eq 0)
}

# The stand-in for gh: `release view` answers whether the draft is one, and
# `release download` copies the served directory.
$global:MohurDraft = $null
$global:MohurIsDraft = 'true'
$global:MohurDuring = $null
$global:MohurDrops = $false
function global:gh {
  if ($args[0] -ne 'release') { throw "gh $args is not stood in for" }
  if (-not $global:MohurDraft) { $global:LASTEXITCODE = 1; return }
  $global:LASTEXITCODE = 0
  switch ($args[1]) {
    'view' { return $global:MohurIsDraft }
    'download' {
      $dir = $args[[array]::IndexOf($args, '--dir') + 1]
      Copy-Item (Join-Path $global:MohurDraft '*') $dir -Force
      if ($global:MohurDuring) { & $global:MohurDuring }
      if ($global:MohurDrops) { $global:LASTEXITCODE = 1 }
    }
    default { throw "gh $args is not stood in for" }
  }
}

$failed = 0
try {
  if (git status --porcelain --untracked-files=all --ignored=matching | Where-Object { $_ -cne '!! .work/' }) { throw 'This checkout has changes, or files that git ignores; release.ps1 signs from one with neither.' }
  foreach ($t in $tag, $other, $strange) {
    if (Invoke-Program { git rev-parse -q --verify "refs/tags/$t" }) { throw "There is a tag $t here already; this test makes and removes it." }
  }
  New-Item -ItemType Directory $tmp | Out-Null
  New-Key "$tmp/key"
  New-Key "$tmp/stranger"
  # And with git's own ssh-keygen, whatever this machine's settings name.
  $who = @('-c', 'user.name=release-sign-test', '-c', 'user.email=test@example.invalid', '-c', 'gpg.format=ssh', '-c', 'gpg.ssh.program=ssh-keygen')
  $ours = $who + @('-c', "user.signingkey=$tmp/key")
  $said = 'release-sign-test: removed when it ends'
  git @ours tag -s -m $said $tag HEAD
  if ($LASTEXITCODE) { throw 'git could not sign a tag with the throwaway key' }
  $beside = Invoke-Program { git @who commit-tree "HEAD^{tree}" -m 'release-sign-test: a commit that is not HEAD' }
  if ($LASTEXITCODE -or -not $beside) { throw 'git commit-tree failed' }
  git @ours tag -s -m $said $other $beside
  git @who -c "user.signingkey=$tmp/stranger" tag -s -m $said $strange HEAD

  # Main as it stands after HEAD: it trusts the key, and its own copies of the
  # scripts leave a mark if anything runs them.
  $env:GIT_INDEX_FILE = "$tmp/index"
  try {
    git read-tree HEAD
    Write-Lf "$tmp/list" ('test@example.invalid namespaces="git" ' + (Get-Content "$tmp/key.pub") + "`n")
    Write-Lf "$tmp/marks" "[IO.File]::WriteAllText(`$global:MohurMark, 'ran')`n"
    $changed = [ordered]@{ '.github/commit-signers' = "$tmp/list" }
    foreach ($f in 'signed', 'release', 'release-build') { $changed["scripts/$f.ps1"] = "$tmp/marks" }
    foreach ($f in $changed.Keys) { git update-index --add --cacheinfo "100644,$(git hash-object -w $changed[$f]),$f" }
    $tree = git write-tree
  } finally { Remove-Item Env:\GIT_INDEX_FILE }
  $main = Invoke-Program { git @who commit-tree $tree -p HEAD -m 'release-sign-test: main after the tag' }
  if ($LASTEXITCODE -or -not $main) { throw 'git commit-tree failed' }

  $signers = "$tmp/signers"
  $strangers = "$tmp/strangers"
  Write-Lf $signers ("releases@denyfirst.dev namespaces=`"$purpose`" " + (Get-Content "$tmp/key.pub") + "`n")
  Write-Lf $strangers ("releases@denyfirst.dev namespaces=`"$purpose`" " + (Get-Content "$tmp/stranger.pub") + "`n")

  # The draft a faithful build-release.yml would stage: this tag, built here.
  $built = Join-Path $root ".work/release/$tag"
  if (Test-Path $built) { Remove-Item -Recurse -Force $built }
  & (Join-Path $PSScriptRoot 'release-build.ps1') -Version $tag | Out-Null
  $good = Join-Path $tmp 'good'
  Copy-Item -Recurse $built $good
  $amd64 = "mohurd_${tag}_linux_amd64"
  # BUILD as the workflow leaves it, with three lines about its runner, and on
  # the list.
  $record = [IO.File]::ReadAllText("$good/BUILD")
  $plain = [IO.File]::ReadAllText("$good/SHA256SUMS")
  $runner = "goroot /home/runner/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.27.5.linux-amd64`nrunner Linux X64`nworkflow 4711`n"
  function Set-Record([string]$dir, [string]$to) {
    Write-Lf "$dir/BUILD" $to
    Write-Lf "$dir/SHA256SUMS" ((Get-Sha "$dir/BUILD") + "  BUILD`n" + $plain)
  }
  Set-Record $good ($record + $runner)
  $mine = "BUILD is not of $tag as it is built here. Different: "
  $theirs = 'BUILD holds something other than what the workflow writes'

  # A fresh copy of the good draft to change.
  function New-Draft([string]$name) {
    $d = Join-Path $tmp "draft-$name"
    Copy-Item -Recurse $good $d
    return $d
  }
  # Runs release.ps1; returns '' when it signed, or why it refused.
  function Invoke-Release([string]$t = $tag, [string]$with = $signers, [string]$key = "$tmp/key", [string]$from = $main) {
    try { & $release -Tag $t -SigningKey $key -AllowedSigners $with -Main $from | Out-Null; return '' } catch { return "$_" }
  }
  # In place of ssh-keygen where release.ps1 signs. It leaves half a signature
  # or none, and ends as it is told to; whoever only checks one gets the real
  # program, which git and the shell start by themselves.
  function Set-Signer([string]$leaves, [int]$code) {
    $global:MohurLeaves = $leaves; $global:MohurCode = $code
    function global:ssh-keygen {
      if ($global:MohurLeaves) { [IO.File]::WriteAllText("$($args[-1]).sig", $global:MohurLeaves) }
      $global:LASTEXITCODE = $global:MohurCode
    }
  }
  $signature = Join-Path $signedDir "$tag/SHA256SUMS.sig"
  $signedList = Join-Path $signedDir "$tag/SHA256SUMS"

  $cases = [ordered]@{
    'good'      = @{ Why = 'a draft that is what the tag builds is signed'; Set = { $global:MohurDraft = New-Draft good } }
    'resign'    = @{ Why = "the draft's own signature is replaced by a good one"
      Set = { $d = New-Draft resign; Write-Lf "$d/SHA256SUMS.sig" "not a signature`n"; $global:MohurDraft = $d } }
    'stale'     = @{ Why = 'a refused run leaves no signature from an earlier one'; Refuse = 'There is no release'; Set = { $global:MohurDraft = $null } }
    'source'    = @{ Why = 'a draft built from other source'; Refuse = "is not what $tag builds here"
      Set = {
        $d = New-Draft source
        [IO.File]::AppendAllText("$d/$amd64", 'x')
        $list = [IO.File]::ReadAllText("$d/SHA256SUMS")
        $line = ($list.Split("`n") | Where-Object { $_ -like "*  $amd64" })
        Write-Lf "$d/SHA256SUMS" $list.Replace($line, (Get-Sha "$d/$amd64") + "  $amd64")
        $global:MohurDraft = $d } }
    'changed'   = @{ Why = 'a file changed after its list was written'; Refuse = 'install.sh does not have the hash'
      Set = { $d = New-Draft changed; [IO.File]::AppendAllText("$d/install.sh", "id`n"); $global:MohurDraft = $d } }
    'extra'     = @{ Why = 'a file the release does not hold'; Refuse = 'Not expected: mohurd.'
      Set = { $d = New-Draft extra; Copy-Item "$d/$amd64" "$d/mohurd"; $global:MohurDraft = $d } }
    'missing'   = @{ Why = 'a file missing from the draft'; Refuse = 'Missing: install.sh'
      Set = { $d = New-Draft missing; Remove-Item "$d/install.sh"; $global:MohurDraft = $d } }
    'bom'       = @{ Why = 'a list with a byte-order mark in front'; Refuse = "is not what $tag builds here"
      Set = {
        $d = New-Draft bom
        [IO.File]::WriteAllBytes("$d/SHA256SUMS", [byte[]]([byte[]](0xEF, 0xBB, 0xBF) + [IO.File]::ReadAllBytes("$d/SHA256SUMS")))
        $global:MohurDraft = $d } }
    'malformed' = @{ Why = 'a list with a line that is not a hash'; Refuse = "is not what $tag builds here"
      Set = { $d = New-Draft malformed; [IO.File]::AppendAllText("$d/SHA256SUMS", "not a hash  install.sh`n"); $global:MohurDraft = $d } }
    'unlisted'  = @{ Why = 'a BUILD that the list does not name'; Refuse = 'BUILD does not have the hash'
      Set = { $d = New-Draft unlisted; Write-Lf "$d/SHA256SUMS" $plain; $global:MohurDraft = $d } }
    'record'    = @{ Why = 'a draft that does not say how it was built'; Refuse = 'Missing: BUILD'
      Set = { $d = New-Draft record; Remove-Item "$d/BUILD"; $global:MohurDraft = $d } }
    'tag'       = @{ Why = 'a BUILD of another tag'; Refuse = "${mine}tag"
      Set = { $d = New-Draft tag; Set-Record $d ($record.Replace("tag $tag", 'tag v0.0.1') + $runner); $global:MohurDraft = $d } }
    'commit'    = @{ Why = 'a BUILD of another commit'; Refuse = "${mine}commit"
      Set = { $d = New-Draft commit; Set-Record $d (($record -replace 'commit [0-9a-f]{40}', "commit $beside") + $runner); $global:MohurDraft = $d } }
    'toolchain' = @{ Why = 'a BUILD with another Go'; Refuse = "${mine}toolchain"
      Set = { $d = New-Draft toolchain; Set-Record $d (($record -replace 'toolchain go', 'toolchain go9') + $runner); $global:MohurDraft = $d } }
    'script'    = @{ Why = 'a BUILD by another build script'; Refuse = "${mine}buildscript"
      Set = { $d = New-Draft script; Set-Record $d (($record -replace 'buildscript [0-9a-f]{64}', ('buildscript ' + '0' * 64)) + $runner); $global:MohurDraft = $d } }
    'norunner'  = @{ Why = 'a BUILD that no workflow wrote'; Refuse = $theirs
      Set = { $d = New-Draft norunner; Set-Record $d $record; $global:MohurDraft = $d } }
    'escape'    = @{ Why = 'a BUILD with what a terminal would act on'; Refuse = $theirs
      Set = { $d = New-Draft escape; Set-Record $d ($record + $runner.Replace('X64', "X64$([char]27)[2K")); $global:MohurDraft = $d } }
    'more'      = @{ Why = 'a BUILD with a second answer'; Refuse = $theirs
      Set = { $d = New-Draft more; Set-Record $d ($record + $runner + "tag v0.0.1`n"); $global:MohurDraft = $d } }
    'published' = @{ Why = 'a release that is already published'; Refuse = 'is already published'
      Set = { $global:MohurDraft = New-Draft published; $global:MohurIsDraft = 'false' } }
    'purpose'   = @{ Why = 'a number that servers take only when it is signed for "file"'; Refuse = "No server would take v0.3.0-rc0 signed for $purpose"; Tag = 'v0.3.0-rc0'
      Set = { $global:MohurDraft = New-Draft purpose } }
    'nokey'     = @{ Why = 'a machine without the release key'; Refuse = "There is no signing key at $tmp/none"; Key = "$tmp/none"
      Set = { $global:MohurDraft = New-Draft nokey } }
    'notag'     = @{ Why = 'a tag that is not here'; Refuse = 'There is no tag v9999.0.0-rc9 here'; Tag = 'v9999.0.0-rc9'
      Set = { $global:MohurDraft = New-Draft notag } }
    'mute'      = @{ Why = 'a git that cannot say what is changed'; Refuse = 'git could not say whether the checkout has changes'
      Set = { $global:MohurDraft = New-Draft mute; Set-Shell @{ TMP = "$tmp/none"; TEMP = "$tmp/none"; TMPDIR = "$tmp/none" } } }
    'offline'   = @{ Why = "main that cannot be fetched, with an older one here"; Refuse = 'Fetching main failed'; Main = ''
      Set = {
        $global:MohurDraft = New-Draft offline
        Set-Shell @{ GIT_CONFIG_COUNT = '1'; GIT_CONFIG_KEY_0 = "url.$tmp/none.insteadOf"; GIT_CONFIG_VALUE_0 = "$(git remote get-url origin)" } } }
    'dropped'   = @{ Why = 'a download that broke off after the last file'; Refuse = "Downloading the draft $tag failed"
      Set = { $global:MohurDraft = New-Draft dropped; $global:MohurDrops = $true } }
    'half'      = @{ Why = 'a signing that fails, and its half signature is left nowhere'; Refuse = 'Signing failed'
      Set = { $global:MohurDraft = New-Draft half; Set-Signer 'half a signature' 255 } }
    'none'      = @{ Why = 'a signing that says it is done and leaves nothing'; Refuse = 'Signing failed'
      Set = { $global:MohurDraft = New-Draft none; Set-Signer '' 0 } }
    'elsewhere' = @{ Why = 'a checkout that is not the tag'; Refuse = 'Check out the tag first'; Tag = $other
      Set = { $global:MohurDraft = New-Draft elsewhere } }
    'untrusted' = @{ Why = 'a tag that a stranger signed'; Refuse = "is not signed by a key in main's"; Tag = $strange
      Set = { $global:MohurDraft = New-Draft untrusted } }
    'added'     = @{ Why = 'a file that nobody committed, in the source'; Refuse = "The checkout of $tag has changes: ?? cmd/mohurd/zz_release_sign_test.go"
      Set = { Write-Lf $added "package main`n"; $global:MohurDraft = New-Draft added } }
    'hidden'    = @{ Why = 'a file that git ignores, in the source'; Refuse = "The checkout of $tag has changes: !! cmd/mohurd/zz_release_sign_test.log"
      Set = { Write-Lf $hidden "x`n"; $global:MohurDraft = New-Draft hidden } }
    'late'      = @{ Why = 'a file that appears after the first look'; Refuse = 'The working tree has changes: ?? cmd/mohurd/zz_release_sign_test.go'
      Set = { $global:MohurDraft = New-Draft late; $global:MohurDuring = { Write-Lf $added "package main`n" } } }
    'latehid'   = @{ Why = 'and one that git ignores'; Refuse = 'The working tree has changes: !! cmd/mohurd/zz_release_sign_test.log'
      Set = { $global:MohurDraft = New-Draft latehid; $global:MohurDuring = { Write-Lf $hidden "x`n" } } }
    'assumed'   = @{ Why = 'a changed script that git was told to take as unchanged'; Refuse = "The checkout of $tag has changes:  M scripts/signed.ps1"
      Set = { Set-HiddenChange 'scripts/signed.ps1' '--assume-unchanged' ([IO.File]::ReadAllText("$tmp/marks")); $global:MohurDraft = New-Draft assumed } }
    'skipped'   = @{ Why = 'a changed script that git was told to skip'; Refuse = "The checkout of $tag has changes:  M scripts/signed.ps1"
      Set = { Set-HiddenChange 'scripts/signed.ps1' '--skip-worktree' ([IO.File]::ReadAllText("$tmp/marks")); $global:MohurDraft = New-Draft skipped } }
    'latemark'  = @{ Why = 'and a source file, changed and hidden after the first look'; Refuse = 'The working tree has changes:  M cmd/mohurd/main.go'
      Set = { $global:MohurDraft = New-Draft latemark; $global:MohurDuring = { Set-HiddenChange 'cmd/mohurd/main.go' '--assume-unchanged' "package main`n" } } }
    'stranger'  = @{ Why = 'a signature .allowed_signers does not accept'; Refuse = 'does not verify'; Signers = $strangers
      Set = { $global:MohurDraft = New-Draft stranger } }
  }

  foreach ($name in $cases.Keys) {
    if ($Only.Count -and $Only -notcontains $name) { continue }
    $c = $cases[$name]
    $global:MohurIsDraft = 'true'; $global:MohurDuring = $null; $global:MohurDrops = $false
    & $c.Set
    $t = $tag; if ($c.ContainsKey('Tag')) { $t = $c.Tag }
    $with = $signers; if ($c.ContainsKey('Signers')) { $with = $c.Signers }
    $key = "$tmp/key"; if ($c.ContainsKey('Key')) { $key = $c.Key }
    $from = $main; if ($c.ContainsKey('Main')) { $from = $c.Main }
    $why = Invoke-Release $t $with $key $from
    Restore-Shell
    Remove-Item function:ssh-keygen -ErrorAction SilentlyContinue
    Restore-Files
    Remove-Item -Force $added, $hidden -ErrorAction SilentlyContinue
    $left = @(Get-ChildItem $signedDir -Recurse -Filter '*.sig' -ErrorAction SilentlyContinue)
    if ($c.ContainsKey('Refuse')) {
      if (-not $why) { $wrong = 'it was signed' }
      elseif (-not $why.Contains($c.Refuse)) { $wrong = "refused for another reason: $why" }
      elseif ($left.Count) { $wrong = "a signature was left: $($left[0].FullName)" }
      else { $wrong = '' }
    } else {
      if ($why) { $wrong = "refused: $why" }
      elseif (-not (Test-Signature $signers $signedList)) { $wrong = 'the signature left does not verify' }
      elseif ((Get-Sha $signedList) -ne (Get-Sha "$good/SHA256SUMS")) { $wrong = 'it signed another list' }
      else { $wrong = '' }
    }
    if (-not $wrong -and $env:GIT_INDEX_FILE) { $wrong = "it left git with another list of files: $env:GIT_INDEX_FILE" }
    if (-not $wrong -and (Test-Path $global:MohurMark)) { $wrong = 'a script ran that is not the tag''s' }
    if ($wrong) { Write-Host "WRONG $($c.Why): $wrong" -ForegroundColor Red; $failed++ }
    else { Write-Host "ok    $($c.Why)" -ForegroundColor Green }
  }
} finally {
  Restore-Shell
  Restore-Files
  # By the plain name: "function:global:gh" finds the function and leaves it.
  Remove-Item function:gh, function:ssh-keygen -ErrorAction SilentlyContinue
  Remove-Variable -Scope Global MohurDraft, MohurIsDraft, MohurDuring, MohurDrops, MohurLeaves, MohurCode, MohurMark -ErrorAction SilentlyContinue
  Remove-Item -Force $added, $hidden -ErrorAction SilentlyContinue
  foreach ($t in $tag, $other, $strange) { Invoke-Program { git tag -d $t 2>&1 } | Out-Null }
  foreach ($p in $tmp, $signedDir, (Join-Path $root ".work/release/$tag")) {
    if (Test-Path $p) { Remove-Item -Recurse -Force $p }
  }
  Pop-Location
}
if ($failed) { throw "release.ps1 answered $failed case(s) wrongly." }
Write-Host 'release.ps1 answered every case rightly.'
