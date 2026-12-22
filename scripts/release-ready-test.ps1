# Shows that release-ready.ps1 lets a tagged commit be built only when no pull
# request of this repository waits and CI passed on main for that commit.
# GitHub is a stand-in, a gh function that gives the answers of each case.
#
#   ./scripts/release-ready-test.ps1
$ErrorActionPreference = 'Stop'
$ready = Join-Path $PSScriptRoot 'release-ready.ps1'
$commit = 'a' * 40

# Answers CI's runs one after another, the last one again and again; $null is
# a gh that failed.
$global:MohurPulls = '[]'
$global:MohurRuns = @()
$global:MohurAsked = @()
function global:gh {
  $global:MohurAsked += , "$args"
  if ($args[0] -eq 'pr') { $answer = $global:MohurPulls } else {
    $answer = $global:MohurRuns[0]
    if ($global:MohurRuns.Count -gt 1) { $global:MohurRuns = @($global:MohurRuns[1..($global:MohurRuns.Count - 1)]) }
  }
  if ($null -eq $answer) { $global:LASTEXITCODE = 1; return }
  $global:LASTEXITCODE = 0
  # As a program does: line by line.
  $answer -split "`n"
}
function Get-Run([string]$status = 'completed', [string]$conclusion = 'success', [string]$sha = $commit, [string]$event = 'push', [string]$branch = 'main') {
  $said = 'null'
  if ($conclusion) { $said = "`"$conclusion`"" }
  return "{`"status`":`"$status`",`"conclusion`":$said,`"head_sha`":`"$sha`",`"event`":`"$event`",`"head_branch`":`"$branch`",`"html_url`":`"https://github.com/x/runs/1`"}"
}
function Get-Runs { return "{`"total_count`":$($args.Count),`n`"workflow_runs`":[$($args -join ',')]}" }
$passed = Get-Runs (Get-Run)
$none = Get-Runs
$running = Get-Runs (Get-Run in_progress '')
function Get-Pull([int]$n, [bool]$fork) { return "{`"number`":$n,`"isCrossRepository`":$("$fork".ToLower())}" }
$forks = '[' + ((1..40 | ForEach-Object { Get-Pull $_ $true }) -join ",`n") + ']'

$failed = 0
function Test-Case([string]$why, [string]$refuse, $pulls, [object[]]$runs, [bool]$pushed = $true, [string]$of = $commit) {
  $global:MohurPulls = $pulls; $global:MohurRuns = $runs; $global:MohurAsked = @()
  try { & $ready -Commit $of -Pushed:$pushed -Repository denyfirst/mohur -Polls 6 -MissingPolls 3 -Every 0 6>$null | Out-Null; $said = '' } catch { $said = "$_" }
  if ($refuse -and -not $said) { $wrong = 'it was ready' }
  elseif (-not $refuse -and $said) { $wrong = $said }
  elseif ($refuse -and -not $said.Contains($refuse)) { $wrong = "refused for another reason: $said" }
  else { $wrong = '' }
  if ($wrong) { Write-Host "WRONG ${why}: $wrong" -ForegroundColor Red; $script:failed++ } else { Write-Host "ok    $why" -ForegroundColor Green }
}

try {
  Test-Case 'nothing waits, CI passed' '' '[]' @($passed)
  if (-not @($global:MohurAsked | Where-Object { $_ -like "*repos/denyfirst/mohur/actions/workflows/ci.yml/runs?head_sha=$commit&event=push&branch=main*" }).Count) {
    Write-Host "WRONG asked something else: $($global:MohurAsked -join ' | ')" -ForegroundColor Red; $failed++
  }

  Test-Case 'pull requests from forks stop nothing' '' $forks @($passed)
  Test-Case 'one of ours waits' 'is open against main: #7.' "[$(Get-Pull 7 $false)]" @($passed)
  Test-Case 'one of ours waits behind forty from forks' 'is open against main: #41.' $forks.Replace(']', ",$(Get-Pull 41 $false)]") @($passed)
  Test-Case 'more than are read' 'At least 1000 pull requests' ('[' + ((1..1000 | ForEach-Object { Get-Pull $_ $true }) -join ',') + ']') @($passed)
  Test-Case 'GitHub does not say what waits' 'did not say which pull requests' $null @($passed)
  Test-Case 'a build started by hand does not ask what waits' '' "[$(Get-Pull 7 $false)]" @($passed) $false

  Test-Case 'CI still runs, then passes' '' '[]' @($none, $running, $running, $passed)
  Test-Case 'CI still runs, then fails' 'did not pass' '[]' @($running, (Get-Runs (Get-Run completed failure)))
  foreach ($end in 'failure', 'cancelled', 'timed_out', 'skipped', 'neutral') { Test-Case "CI ended as $end" "${commit}: $end" '[]' @((Get-Runs (Get-Run completed $end))) }
  Test-Case 'the newest run counts, a pass before it does not' 'failure' '[]' @((Get-Runs (Get-Run completed failure) (Get-Run)))
  Test-Case 'CI never ends' 'had not finished' '[]' @($running)
  Test-Case 'CI never ran' 'never ran on main' '[]' @($none)
  Test-Case 'a green run of another commit' 'never ran on main' '[]' @((Get-Runs (Get-Run completed success ('b' * 40))))
  Test-Case 'a green run of a pull request' 'never ran on main' '[]' @((Get-Runs (Get-Run completed success $commit pull_request)))
  Test-Case 'a green run of another branch' 'never ran on main' '[]' @((Get-Runs (Get-Run completed success $commit push side)))
  Test-Case 'GitHub answers late' '' '[]' @($null, $null, $passed)
  Test-Case 'GitHub never answers' 'had not finished' '[]' @($null)
  foreach ($odd in 'main', "$commit`n", ('A' * 40 + 'x'), "$commit&event=x") { Test-Case "the commit '$($odd.Replace("`n", '\n'))'" 'Commit' '[]' @($passed) $true $odd }
} finally {
  Remove-Item function:global:gh -ErrorAction SilentlyContinue
  Remove-Variable -Scope Global MohurPulls, MohurRuns, MohurAsked -ErrorAction SilentlyContinue
}
if ($failed) { throw "release-ready.ps1 answered $failed case(s) wrongly." }
Write-Host 'release-ready.ps1 answered every case rightly.'
