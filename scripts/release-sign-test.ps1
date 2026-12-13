# Shows that release.ps1 signs a draft only when it holds exactly the files the
# tag builds here, and leaves no signature behind otherwise. GitHub is a
# stand-in, a gh function that serves a directory as the draft, and a
# throwaway key signs. For the run it tags HEAD v0.0.0-rc0 in this checkout,
# and a commit beside HEAD v0.0.0-rc1; both tags are removed again.
# It runs in Windows PowerShell and in PowerShell on Linux; CI runs it on both.
#
#   ./scripts/release-sign-test.ps1                    # every case
#   ./scripts/release-sign-test.ps1 -Only good,stale   # some (the sabotage tool)
param([string[]]$Only = @())
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
$tag = 'v0.0.0-rc0'
$other = 'v0.0.0-rc1'
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('mohur-sign-' + [guid]::NewGuid())
$release = Join-Path $PSScriptRoot 'release.ps1'
$signedDir = Join-Path $root '.work/signed'

function Invoke-Program([scriptblock]$Run) {
  $saved = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { & $Run } finally { $ErrorActionPreference = $saved }
}
function New-Key([string]$path) {
  $p = Start-Process ssh-keygen -NoNewWindow -Wait -PassThru -ArgumentList "-q -t ed25519 -N `"`" -C test -f `"$path`""
  if ($p.ExitCode) { throw "ssh-keygen could not make $path" }
}
function Write-Lf([string]$path, [string]$text) { [IO.File]::WriteAllText($path, $text) }
function Get-Sha([string]$path) { (Get-FileHash -Algorithm SHA256 $path).Hash.ToLower() }
# The shell opens the list as ssh-keygen's stdin, as in release.ps1, so its
# bytes arrive unchanged; checked here on its own.
function Test-Signature([string]$signers, [string]$list) {
  if ([Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT) {
    Invoke-Program { cmd /c "ssh-keygen -Y verify -f `"$signers`" -I releases@denyfirst.dev -n file -s `"$list.sig`" < `"$list`"" } | Out-Host
  } else {
    Invoke-Program { sh -c "ssh-keygen -Y verify -f '$signers' -I releases@denyfirst.dev -n file -s '$list.sig' < '$list'" } | Out-Host
  }
  return ($LASTEXITCODE -eq 0)
}

# The stand-in for gh: `release view` answers whether the draft is one, and
# `release download` copies the served directory.
$global:MohurDraft = $null
$global:MohurIsDraft = 'true'
function global:gh {
  if ($args[0] -ne 'release') { throw "gh $args is not stood in for" }
  if (-not $global:MohurDraft) { $global:LASTEXITCODE = 1; return }
  $global:LASTEXITCODE = 0
  switch ($args[1]) {
    'view' { return $global:MohurIsDraft }
    'download' {
      $dir = $args[[array]::IndexOf($args, '--dir') + 1]
      Copy-Item (Join-Path $global:MohurDraft '*') $dir -Force
    }
    default { throw "gh $args is not stood in for" }
  }
}

$failed = 0
try {
  foreach ($t in $tag, $other) {
    if (Invoke-Program { git rev-parse -q --verify "refs/tags/$t" }) { throw "There is a tag $t here already; this test makes and removes it." }
  }
  New-Item -ItemType Directory $tmp | Out-Null
  # With a message, so a checkout that signs every tag needs no editor.
  $who = @('-c', 'user.name=release-sign-test', '-c', 'user.email=test@example.invalid')
  git @who tag -m 'release-sign-test: removed when it ends' $tag HEAD
  $beside = Invoke-Program { git @who commit-tree "HEAD^{tree}" -m 'release-sign-test: a commit that is not HEAD' }
  if ($LASTEXITCODE -or -not $beside) { throw 'git commit-tree failed' }
  git @who tag -m 'release-sign-test: removed when it ends' $other $beside

  New-Key "$tmp/key"
  New-Key "$tmp/stranger"
  $signers = "$tmp/signers"
  $strangers = "$tmp/strangers"
  Write-Lf $signers ('releases@denyfirst.dev namespaces="file" ' + (Get-Content "$tmp/key.pub") + "`n")
  Write-Lf $strangers ('releases@denyfirst.dev namespaces="file" ' + (Get-Content "$tmp/stranger.pub") + "`n")

  # The draft a faithful build-release.yml would stage: this tag, built here.
  $built = Join-Path $root ".work/release/$tag"
  if (Test-Path $built) { Remove-Item -Recurse -Force $built }
  & (Join-Path $PSScriptRoot 'release-build.ps1') -Version $tag | Out-Null
  $good = Join-Path $tmp 'good'
  Copy-Item -Recurse $built $good
  $amd64 = "mohurd_${tag}_linux_amd64"

  # A fresh copy of the good draft to change.
  function New-Draft([string]$name) {
    $d = Join-Path $tmp "draft-$name"
    Copy-Item -Recurse $good $d
    return $d
  }
  # Runs release.ps1; returns '' when it signed, or why it refused.
  function Invoke-Release([string]$t = $tag, [string]$with = $signers) {
    try { & $release -Tag $t -SigningKey "$tmp/key" -AllowedSigners $with | Out-Null; return '' } catch { return "$_" }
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
    'published' = @{ Why = 'a release that is already published'; Refuse = 'is already published'
      Set = { $global:MohurDraft = New-Draft published; $global:MohurIsDraft = 'false' } }
    'elsewhere' = @{ Why = 'a checkout that is not the tag'; Refuse = 'Check out the tag first'; Tag = $other
      Set = { $global:MohurDraft = New-Draft elsewhere } }
    'stranger'  = @{ Why = 'a signature .allowed_signers does not accept'; Refuse = 'does not verify'; Signers = $strangers
      Set = { $global:MohurDraft = New-Draft stranger } }
  }

  foreach ($name in $cases.Keys) {
    if ($Only.Count -and $Only -notcontains $name) { continue }
    $c = $cases[$name]
    $global:MohurIsDraft = 'true'
    & $c.Set
    $t = $tag; if ($c.ContainsKey('Tag')) { $t = $c.Tag }
    $with = $signers; if ($c.ContainsKey('Signers')) { $with = $c.Signers }
    $why = Invoke-Release $t $with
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
    if ($wrong) { Write-Host "WRONG $($c.Why): $wrong" -ForegroundColor Red; $failed++ }
    else { Write-Host "ok    $($c.Why)" -ForegroundColor Green }
  }
} finally {
  Remove-Item function:global:gh -ErrorAction SilentlyContinue
  Remove-Variable -Scope Global MohurDraft, MohurIsDraft -ErrorAction SilentlyContinue
  foreach ($t in $tag, $other) { Invoke-Program { git tag -d $t 2>&1 } | Out-Null }
  foreach ($p in $tmp, $signedDir, (Join-Path $root ".work/release/$tag")) {
    if (Test-Path $p) { Remove-Item -Recurse -Force $p }
  }
  Pop-Location
}
if ($failed) { throw "release.ps1 answered $failed case(s) wrongly." }
Write-Host 'release.ps1 answered every case rightly.'
