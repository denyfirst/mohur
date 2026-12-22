<#
.SYNOPSIS
  Checks that a tagged commit is ready to be released: nothing of ours waits
  to be merged, and CI passed on main for exactly this commit.

.DESCRIPTION
  With -Pushed, for a tag that was just pushed, it refuses while a pull
  request from this repository is open against main. A release cut one merge
  early holds none of the change it was for, and every later check passes,
  because the source is good; it is only not the source anybody meant. Porch
  shipped such a release three times before its build refused them. Tags
  cannot be moved or deleted, so the cure is the next number.

  Pull requests from forks are counted in the log and stop nothing: anyone
  with a GitHub account can open one, and could keep every release from being
  built.

  CI runs on main for each merge. A tag is often pushed while it still runs,
  so this waits for it, and refuses when it failed, was cancelled or never
  ran.

  build-release.yml runs it with a token that can only read.
#>
param(
  [Parameter(Mandatory)][ValidatePattern('\A[0-9a-f]{40}\z')][string]$Commit,
  [switch]$Pushed,
  [string]$Repository = $env:GITHUB_REPOSITORY,
  # How often CI is asked about, how many seconds apart, and how often it may
  # be missing: a merge starts it within seconds.
  [int]$Polls = 150,
  [int]$Every = 20,
  [int]$MissingPolls = 15
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

# What gh says, as one text; $null when it fails, whose own words are in the
# log. The text and not what it holds: PowerShell 7 reads an empty list as
# nothing at all, which must not look like no answer.
function Get-Answer([scriptblock]$Run) {
  $saved = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { $text = & $Run } finally { $ErrorActionPreference = $saved }
  if ($LASTEXITCODE -or -not $text) { return $null }
  return $text -join "`n"
}

if ($Pushed) {
  $most = 1000
  $said = Get-Answer { gh pr list --repo $Repository --state open --base main --limit $most --json 'number,isCrossRepository' }
  if ($null -eq $said) { throw 'GitHub did not say which pull requests are open. Nothing is built; run the workflow again for this tag.' }
  $open = @($said | ConvertFrom-Json | ForEach-Object { $_ })
  $ours = @($open | Where-Object { -not $_.isCrossRepository } | ForEach-Object { "#$($_.number)" })
  if ($ours.Count) { throw "A pull request of this repository is open against main: $($ours -join ', '). Nothing is built. Merge or close it, then cut the next number." }
  if ($open.Count -ge $most) { throw "At least $most pull requests are open, so one of ours may not be among those read. Nothing is built. Look at them, then run the workflow for this tag." }
  Write-Host "No pull request of this repository waits on main. From forks, which stop nothing: $($open.Count)."
}

$missing = 0
for ($i = 1; $i -le $Polls; $i++) {
  if ($i -gt 1) { Start-Sleep -Seconds $Every }
  $said = Get-Answer { gh api "repos/$Repository/actions/workflows/ci.yml/runs?head_sha=$Commit&event=push&branch=main&per_page=10" }
  if ($null -eq $said) { Write-Host 'GitHub did not answer; asking again.'; continue }
  $answer = $said | ConvertFrom-Json
  # Newest first. What was asked for is checked too, so an answer to another
  # question never counts.
  $run = @($answer.workflow_runs | Where-Object { $_.head_sha -ceq $Commit -and $_.event -ceq 'push' -and $_.head_branch -ceq 'main' }) | Select-Object -First 1
  if (-not $run) {
    $missing++
    if ($missing -ge $MissingPolls) { throw "CI never ran on main for $Commit. A release is cut from a merge on main. Nothing is built." }
    Write-Host 'CI has not started on main for this commit yet.'
    continue
  }
  if ($run.status -cne 'completed') { Write-Host "CI is $($run.status) on main for this commit."; continue }
  if ($run.conclusion -cne 'success') { throw "CI on main did not pass for ${Commit}: $($run.conclusion), $($run.html_url). Nothing is built. Run it again if it failed by chance, then run this workflow for the tag." }
  Write-Host "CI passed on main for $Commit."
  return
}
throw "CI had not finished on main for $Commit after $Polls looks. Nothing is built. Run the workflow for this tag once it passed."
