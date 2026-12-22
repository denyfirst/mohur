# Shows that the publish block in docs/RELEASING.md publishes a release only
# when the draft holds exactly what release.ps1 checked and signed, and the
# notes. The block is taken from the document as it is; GitHub is a stand-in,
# a gh function that keeps the draft in a directory.
# It is for Windows PowerShell, where the maintainer pastes it.
#
#   ./scripts/release-publish-test.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('mohur-publish-test-' + [guid]::NewGuid())

$text = [IO.File]::ReadAllText((Join-Path $root 'docs/RELEASING.md')).Replace("`r`n", "`n")
$found = [regex]::Matches($text, '<!-- scripts/release-publish-test\.ps1 runs this block as it is here\. -->\n```powershell\n([^`]*(?:`(?!``)[^`]*)*)```\n')
if ($found.Count -ne 1) { throw "docs/RELEASING.md holds $($found.Count) publish blocks marked for this test, not one." }
$block = $found[0].Groups[1].Value
# Pasted at a prompt, an `if` runs as soon as its brace closes at the end of a
# line, so what follows it has to stand on that line.
if ($block -match '(?m)^\s*else') { throw 'A line of the publish block starts with else, which a prompt would run on its own.' }
if ([regex]::Matches($block, 'gh release edit v0\.1\.0 --draft=false').Count -ne 1) { throw 'The publish block does not publish exactly once.' }

$global:MohurDraft = Join-Path $tmp 'draft'
$global:MohurBody = ''
$global:MohurPublished = $false
$global:MohurChange = $null
$global:MohurFails = ''
# Stands in for gh. MohurFails names a command that fails, MohurChange
# something that happens to the draft after the upload.
function global:gh {
  $what = "$($args[0]) $($args[1])"
  if ($args[2] -ne 'v0.1.0') { throw "gh $args is about another release" }
  $global:LASTEXITCODE = 0
  if ($global:MohurFails -and "gh $args" -like "*$global:MohurFails*") { $global:LASTEXITCODE = 1; return }
  switch ($what) {
    'release upload' { Copy-Item $args[3] $global:MohurDraft -Force; if ($global:MohurChange) { & $global:MohurChange } }
    'release edit' {
      if ($args[3] -eq '--draft=false') { $global:MohurPublished = $true }
      elseif ($args[3] -eq '--notes-file') { $global:MohurBody = Get-Content $args[4] }
      else { throw "gh $args is not stood in for" }
    }
    'release view' { return $global:MohurBody }
    'release download' {
      if ($args -contains '--pattern') { throw 'only a part of the draft is read back' }
      $dir = $args[[array]::IndexOf($args, '--dir') + 1]
      New-Item -ItemType Directory -Force $dir | Out-Null
      Copy-Item (Join-Path $global:MohurDraft '*') $dir -Force
    }
    default { throw "gh $args is not stood in for" }
  }
}

$files = 'SHA256SUMS', 'BUILD', 'install.sh', 'mohurd_v0.1.0_linux_amd64', 'mohurd_v0.1.0_linux_arm64'
$failed = 0
function Test-Case([string]$why, [string]$stop, [scriptblock]$set) {
  Set-Location $tmp
  foreach ($d in '.work', 'draft') { if (Test-Path "$tmp/$d") { Remove-Item -Recurse -Force "$tmp/$d" } }
  New-Item -ItemType Directory "$tmp/.work/signed/v0.1.0", "$tmp/draft" | Out-Null
  foreach ($f in $files) { foreach ($d in '.work/signed/v0.1.0', 'draft') { [IO.File]::WriteAllText("$tmp/$d/$f", "the bytes of $f") } }
  [IO.File]::WriteAllText("$tmp/.work/signed/v0.1.0/SHA256SUMS.sig", 'signed')
  [IO.File]::WriteAllText("$tmp/.work/NOTES.md", "What changed.`n`nNothing to do.`n")
  $global:MohurBody = 'Built by a workflow. This draft has no signature yet.'
  $global:MohurPublished = $false; $global:MohurChange = $null; $global:MohurFails = ''
  & $set
  # As at a prompt, where a failed command is not the end of what follows.
  $said = & { $ErrorActionPreference = 'Continue'; . ([scriptblock]::Create($block)) } *>&1 | Out-String
  $kept = Test-Path "$tmp/.work/NOTES.md"
  if (-not $stop) {
    if (-not $global:MohurPublished) { $wrong = "not published: $said" } elseif ($said -match 'STOP') { $wrong = $said } elseif ($kept) { $wrong = 'the notes stay for the next release' } else { $wrong = '' }
  } elseif ($global:MohurPublished) { $wrong = 'it was published' } elseif (-not $said.Contains("STOP: $stop")) { $wrong = "it says: $said" } else { $wrong = '' }
  if (@(Get-ChildItem $env:TEMP -Filter 'mohur-publish-*' | Where-Object { $_.Name -notlike 'mohur-publish-test-*' }).Count) { $wrong += ' what was read back was left behind' }
  if ($wrong) { Write-Host "WRONG ${why}: $wrong" -ForegroundColor Red; $script:failed++ } else { Write-Host "ok    $why" -ForegroundColor Green }
}

New-Item -ItemType Directory $tmp | Out-Null
Push-Location $tmp
try {
  $draft = $global:MohurDraft
  $differs = 'the draft does not hold exactly the files release.ps1 checked and signed'
  Test-Case 'the draft that was signed is published' '' { }
  Test-Case 'an older signature on the draft is replaced' '' { [IO.File]::WriteAllText("$draft/SHA256SUMS.sig", 'older') }
  Test-Case 'nothing was signed' '.work\signed\v0.1.0\SHA256SUMS.sig does not exist' { Remove-Item "$tmp/.work/signed/v0.1.0/SHA256SUMS.sig" }
  Test-Case 'there are no notes' '.work\NOTES.md does not exist' { Remove-Item "$tmp/.work/NOTES.md" }
  Test-Case 'the notes did not arrive' 'the notes are not on the release' { $global:MohurFails = '--notes-file' }
  Test-Case 'the notes are empty' 'the notes are not on the release' { [IO.File]::WriteAllText("$tmp/.work/NOTES.md", '') }
  Test-Case 'the signature did not arrive' $differs { $global:MohurFails = 'release upload' }
  Test-Case 'the draft cannot be read back' $differs { $global:MohurFails = 'release download' }
  foreach ($f in $files) { Test-Case "$f was replaced after signing" $differs { $global:MohurChange = [scriptblock]::Create("[IO.File]::WriteAllText('$draft/$f', 'other bytes')") } }
  Test-Case 'the signature was replaced' $differs { $global:MohurChange = { [IO.File]::WriteAllText("$global:MohurDraft/SHA256SUMS.sig", 'other') } }
  Test-Case 'a file was added' $differs { $global:MohurChange = { [IO.File]::WriteAllText("$global:MohurDraft/mohurd", 'one more') } }
  Test-Case 'a file was removed' $differs { $global:MohurChange = { Remove-Item "$global:MohurDraft/install.sh" } }
  Test-Case 'two files changed places' $differs { $global:MohurChange = { $a = "$global:MohurDraft/mohurd_v0.1.0_linux_amd64"; $b = "$global:MohurDraft/mohurd_v0.1.0_linux_arm64"; Move-Item $a "$a.x"; Move-Item $b $a; Move-Item "$a.x" $b } }
} finally {
  Pop-Location
  Remove-Item function:global:gh -ErrorAction SilentlyContinue
  Remove-Variable -Scope Global MohurDraft, MohurBody, MohurPublished, MohurChange, MohurFails -ErrorAction SilentlyContinue
  Remove-Item -Recurse -Force $tmp
}
if ($failed) { throw "The publish block did the wrong thing in $failed case(s)." }
Write-Host 'The publish block did the right thing in every case.'
