# Runs the two statements of docs/RELEASING.md that push a release tag, the dry
# run's and the release's, as they are written there. A pushed tag stays for
# ever, so each pushes only from a checkout of this repository, by the address
# a push goes to, and only a tag on the commit main is on. Anywhere else it
# says STOP and pushes nothing. A shell gets each statement on its input, a
# line at a time, as a window does. The addresses are folders of this test:
# nothing reaches a network.
# It runs in Windows PowerShell and in PowerShell on Linux; CI runs it on both.
#
#   ./scripts/release-push-test.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('mohur-push-test-' + [guid]::NewGuid())
$shell = (Get-Process -Id $PID).Path

$text = [IO.File]::ReadAllText((Join-Path $root 'docs/RELEASING.md')).Replace("`r`n", "`n")
$found = [regex]::Matches($text, '(?m)^if \("\$\(git remote get-url[^`]*?^\} else \{ git push origin (v[0-9.]+(?:-rc[0-9]+)?) \}\n')
$pushes = [regex]::Matches($text, 'git push').Count
if ($found.Count -ne 2 -or $pushes -ne 2) { throw "docs/RELEASING.md pushes $pushes time(s), $($found.Count) of them with the statement this runs; both have to be." }
$dry, $release = @($found | ForEach-Object { [pscustomobject]@{ Text = $_.Value; Tag = $_.Groups[1].Value } })
if ($dry.Tag -notlike '*-rc*' -or $release.Tag -like '*-rc*') { throw "The two statements push $($dry.Tag) and $($release.Tag), not a dry run's tag and a release's." }
foreach ($s in $dry, $release) { if ($s.Text -match '(?m)^\s*else') { throw 'A line of a statement starts with else, which a prompt would run on its own.' } }

$failed = 0
# Runs git with its messages set aside; its answer is what it prints.
function Invoke-Git {
  $saved = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { $said = & git @args 2>&1; if ($LASTEXITCODE) { throw "git $($args -join ' '): $said" } } finally { $ErrorActionPreference = $saved }
  return @($said | Where-Object { $_ -is [string] })
}
function Test-Push($statement, [string]$why, [string]$stop) {
  $saved = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { $said = ($statement.Text + "`n") | & $shell -NoProfile -NonInteractive -Command - 2>&1 | Out-String } finally { $ErrorActionPreference = $saved }
  $there = @(foreach ($r in $repositories) { Invoke-Git -C "$tmp/$r.git" tag | ForEach-Object { "$r $_" } })
  if ($stop) {
    if ($there.Count) { $wrong = "it pushed $($there -join ', ')" } elseif (-not ($said -replace '\s+', ' ').Contains("STOP: $stop")) { $wrong = "it says: $said" } else { $wrong = '' }
  } elseif ("$there" -cne "denyfirst/mohur $($statement.Tag)" -or $said -match 'STOP') { $wrong = "$($there -join ', ') was pushed: $said" } else { $wrong = '' }
  if ($wrong) { Write-Host "WRONG ${why}: $wrong" -ForegroundColor Red; $script:failed++ } else { Write-Host "ok    $why" -ForegroundColor Green }
  foreach ($r in $repositories) { foreach ($t in Invoke-Git -C "$tmp/$r.git" tag) { Invoke-Git -C "$tmp/$r.git" tag -d $t | Out-Null } }
}

$saved = @{}
# Set-Item takes a variable away when it gets no value.
# [Environment]::SetEnvironmentVariable would leave an empty one behind in a
# newer PowerShell, and git takes an empty GIT_WORK_TREE for a setting.
foreach ($k in 'GIT_CONFIG_GLOBAL', 'GIT_CONFIG_NOSYSTEM', 'GIT_DIR', 'GIT_WORK_TREE') { $saved[$k] = [Environment]::GetEnvironmentVariable($k); Set-Item "Env:$k" $null }
New-Item -ItemType Directory $tmp | Out-Null
Push-Location $tmp
try {
  # No setting of the person who runs this, their signing key least of all.
  [IO.File]::WriteAllText("$tmp/gitconfig", "[user]`n`tname = test`n`temail = test@example.invalid`n[init]`n`tdefaultBranch = main`n")
  $env:GIT_CONFIG_GLOBAL = "$tmp/gitconfig"; $env:GIT_CONFIG_NOSYSTEM = '1'
  $at = $tmp.Replace('\', '/')
  $repositories = 'denyfirst/mohur', 'denyfirst/porch-action', 'denyfirst/mohur-site', 'someone/mohur'
  foreach ($r in $repositories) { Invoke-Git init -q --bare "$tmp/$r.git" | Out-Null }
  Invoke-Git init -q "$tmp/work" | Out-Null
  Set-Location "$tmp/work"
  Invoke-Git commit -q --allow-empty -m 'the release' | Out-Null
  Invoke-Git remote add origin "$at/denyfirst/mohur.git" | Out-Null
  $elsewhere = "this is not mohur's repository"
  $another = 'is not on the commit main is on'

  foreach ($s in $dry, $release) { Invoke-Git tag -a -m test $s.Tag | Out-Null }
  Test-Push $dry 'the dry run pushes its tag from this repository' ''
  Test-Push $release 'the release pushes its tag from this repository' ''
  foreach ($r in $repositories[1..3]) {
    Invoke-Git remote set-url origin "$at/$r.git" | Out-Null
    Test-Push $release "no release tag goes to $r" $elsewhere
  }
  Test-Push $dry "nor does a dry run's" $elsewhere
  Invoke-Git remote set-url origin "$at/denyfirst/mohur.git" | Out-Null
  Invoke-Git remote set-url --push origin "$at/denyfirst/porch-action.git" | Out-Null
  Test-Push $release 'nor to another address that only a push takes' $elsewhere
  Invoke-Git remote remove origin | Out-Null
  Test-Push $release 'nor from a folder with no address' $elsewhere
  Invoke-Git remote add origin "$at/denyfirst/mohur.git" | Out-Null

  Invoke-Git commit -q --allow-empty -m 'main moves on' | Out-Null
  Test-Push $release 'a tag that was there already, on an older commit, stays here' "$($release.Tag) $another"
  Test-Push $dry "and so does a dry run's" "$($dry.Tag) $another"
  Invoke-Git tag -d $release.Tag | Out-Null
  Test-Push $release 'and nothing is pushed where the tag was not made' "$($release.Tag) $another"
} finally {
  Pop-Location
  foreach ($k in $saved.Keys) { Set-Item "Env:$k" $saved[$k] }
  Remove-Item -Recurse -Force $tmp
}
if ($failed) { throw "A statement that pushes a tag did the wrong thing in $failed case(s)." }
Write-Host 'A release tag goes only to its own repository, on the commit main is on.'
