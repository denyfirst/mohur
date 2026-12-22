<#
.SYNOPSIS
  Checks that a release tag, or every commit of a pull request, is signed by
  a key that main trusts.

.DESCRIPTION
  .github/commit-signers names the keys. It is read as another branch has it,
  never from what is being checked, so nobody can bring the key that vouches
  for them.

  A tag, with -Tag and -Main:
    - its name is a release, vX.Y.Z, or a candidate for one, vX.Y.Z-rcN;
    - it is an annotated tag, and the tag object carries that same name, so a
      tag signed for one release cannot be pushed again under another;
    - its SSH signature verifies with main's commit-signers;
    - its commit is on main, so a release holds only what was merged.

  A pull request, with -From and -To: every commit in From..To is signed by a
  key in From's commit-signers.

  It works in the repository of the current directory and throws the reason
  when anything is wrong. build-release.yml and reproduce.yml run main's copy
  in a job that holds no token; release.ps1 runs the tag's own, so nothing
  that main got later runs on the machine that holds the release key.

.EXAMPLE
  ./scripts/signed.ps1 -Tag v0.1.0 -Main refs/remotes/origin/main

.EXAMPLE
  ./scripts/signed.ps1 -From refs/remotes/origin/main -To HEAD
#>
[CmdletBinding()]
param(
  [Parameter(Mandatory, ParameterSetName = 'Tag')][AllowEmptyString()][string]$Tag,
  [Parameter(ParameterSetName = 'Tag')][string]$Main = 'refs/remotes/origin/main',
  [Parameter(Mandatory, ParameterSetName = 'Commits')][string]$From,
  [Parameter(Mandatory, ParameterSetName = 'Commits')][string]$To
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

# Runs git and returns what it said, each line as text. Its messages on
# stderr are not failures; $script:code is.
function Invoke-Git {
  $saved = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try { @(& git @args 2>&1 | ForEach-Object { "$_" }) } finally {
    $script:code = $LASTEXITCODE
    $ErrorActionPreference = $saved
  }
}

function Get-Commit([string]$ref) {
  $commit = Invoke-Git rev-parse -q --verify "$ref^{commit}"
  if ($script:code -or -not $commit) { throw "Refused: $ref is no commit here. Fetch it first." }
  return "$commit"
}

# Writes ref's list of trusted keys to a file for git, as plain bytes.
function Save-Signers([string]$ref, [string]$to) {
  $lines = @(Invoke-Git show "${ref}:.github/commit-signers")
  if ($script:code) { throw "Refused: $ref has no .github/commit-signers." }
  if (-not @($lines | Where-Object { $_ -match '\S' -and $_ -notmatch '^\s*#' }).Count) { throw "Refused: .github/commit-signers of $ref names no key." }
  [IO.File]::WriteAllText($to, (($lines -join "`n") + "`n"))
}

# Whether git finds a good SSH signature by a key in signers. The line is
# asked for besides the exit code: with another kind of signature git asks
# another program, whose word is not what counts here.
function Test-Signed([string]$what, [string]$object, [string]$signers) {
  $said = @(Invoke-Git -c "gpg.ssh.allowedSignersFile=$($signers.Replace('\', '/'))" $what $object)
  $bad = $script:code
  $script:said = $said
  return (-not $bad) -and @($said | Where-Object { $_ -cmatch '^Good "git" signature for \S' }).Count -gt 0
}

$signers = Join-Path ([IO.Path]::GetTempPath()) ('mohur-signers-' + [guid]::NewGuid())
try {
  if ($PSCmdlet.ParameterSetName -eq 'Commits') {
    $base = Get-Commit $From
    $head = Get-Commit $To
    Save-Signers $base $signers
    $commits = @(Invoke-Git rev-list "$base..$head")
    if ($script:code -or -not $commits.Count) { throw "Refused: there is no commit between $From and $To." }
    $bad = @($commits | Where-Object { -not (Test-Signed verify-commit $_ $signers) })
    if ($bad.Count) { throw "Refused: $($bad.Count) of $($commits.Count) commits are not signed by a key in .github/commit-signers of ${From}: $($bad -join ', ')" }
    Write-Host "$($commits.Count) commits, each signed by a key that $From trusts."
    return
  }

  # The whole name and only these characters, so none of it can be an option,
  # a path or a second line to what reads it later.
  if ($Tag -cnotmatch '\Av[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(-rc[0-9]{1,3})?\z') { throw 'Refused: a release tag is named vX.Y.Z or vX.Y.Z-rcN.' }
  $ref = "refs/tags/$Tag"
  $null = Invoke-Git rev-parse -q --verify $ref
  if ($script:code) { throw "Refused: there is no tag $Tag here." }
  if ("$(Invoke-Git cat-file -t $ref)" -cne 'tag') { throw "Refused: $Tag is not an annotated tag, and only an annotated tag carries a signature." }
  $object = @(Invoke-Git cat-file tag $ref)
  $head = @(foreach ($line in $object) { if ($line -eq '') { break }; $line })
  if ($head -cnotcontains "tag $Tag") { throw "Refused: $ref holds a tag that was made under another name: $(@($head | Where-Object { $_ -clike 'tag *' }) -join ', ')." }
  if ($head -cnotcontains 'type commit') { throw "Refused: $Tag is not a tag of a commit." }
  if ($object -cnotcontains '-----BEGIN SSH SIGNATURE-----') { throw "Refused: $Tag has no SSH signature." }

  $mainCommit = Get-Commit $Main
  Save-Signers $mainCommit $signers
  if (-not (Test-Signed verify-tag $ref $signers)) { throw "Refused: $Tag is not signed by a key in main's .github/commit-signers. git says: $($script:said -join ' ')" }
  $commit = Get-Commit $ref
  $null = Invoke-Git merge-base --is-ancestor $commit $mainCommit
  if ($script:code) { throw "Refused: $Tag is on $commit, which is not on main. A release holds only what was merged." }
  Write-Host "$Tag is a signed release tag on $commit, which main holds."
} finally {
  Remove-Item -Force $signers -ErrorAction SilentlyContinue
}
