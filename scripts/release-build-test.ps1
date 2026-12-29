# Shows that release-build.ps1 builds the same files whatever Go settings the
# machine has, and whatever lies in the folders above the checkout, and says in
# BUILD how it built them. A maintainer's shell can
# carry such a setting, and so can what `go env -w` once stored: release.ps1
# would then refuse an honest release, and somebody reproducing one would read
# their own settings as tampering. It leaves the plain build in
# .work/release/v0.0.0, which CI compares between Linux and Windows.
# It runs in Windows PowerShell and in PowerShell on Linux; CI runs it on both.
#
#   ./scripts/release-build-test.ps1
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$out = Join-Path $root '.work/release/v0.0.0'
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('mohur-build-test-' + [guid]::NewGuid())
$failed = 0
function Write-Lf([string]$path, [string]$text) { [IO.File]::WriteAllText($path, $text) }
# The shell's variables, an empty one among them.
function Get-Shell { $all = [Environment]::GetEnvironmentVariables(); return @($all.Keys | Sort-Object | ForEach-Object { "$_=$($all[$_])" }) }
# Builds the checkout at $at with the settings given, keeps the result in
# $tmp/$name, and returns '' or why the build failed. The build has to leave
# the shell as it was.
function Invoke-Build([string]$name, [hashtable]$set, [string]$workflow = '', [string]$at = $root) {
  $made = Join-Path $at '.work/release/v0.0.0'
  $saved = @{}
  foreach ($k in $set.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k); Set-Item "Env:$k" $set[$k] }
  $before = Get-Shell
  $more = @{}; if ($workflow) { $more.Workflow = $workflow }
  try {
    # What go writes to stderr stays on the screen. Sent to the log, its first
    # line would be an error to Windows PowerShell and stop the build, and a
    # machine without the modules says there that it downloads them.
    & (Join-Path $at 'scripts/release-build.ps1') -Version v0.0.0 -DryRun @more 6>&1 > "$tmp/log"
    $left = @(Compare-Object $before (Get-Shell) -CaseSensitive | Where-Object { $_.SideIndicator -eq '=>' } | ForEach-Object { $_.InputObject })
    $gone = @(Compare-Object $before (Get-Shell) -CaseSensitive | Where-Object { $_.SideIndicator -eq '<=' } | ForEach-Object { $_.InputObject })
    if ($left.Count -or $gone.Count) { return "it left the shell with $($left -join ', ') and without $($gone -join ', ')" }
    Copy-Item -Recurse $made "$tmp/$name"
    return ''
  } catch { return "$_ $((Get-Content "$tmp/log" -Tail 3 -ErrorAction SilentlyContinue) -join ' ')" } finally {
    foreach ($k in $set.Keys) { Set-Item "Env:$k" $saved[$k] }
    if (Test-Path $made) { Remove-Item -Recurse -Force $made }
  }
}
function Show([string]$why, [string]$wrong) {
  if ($wrong) { Write-Host "WRONG ${why}: $wrong" -ForegroundColor Red; $script:failed++ } else { Write-Host "ok    $why" -ForegroundColor Green }
}

Push-Location $root
try { $own = go env GOROOT } finally { Pop-Location }
if (Test-Path $out) { throw "$out exists; move it away first." }
New-Item -ItemType Directory $tmp, "$tmp/config/go" | Out-Null
try {
  $wrong = Invoke-Build plain @{}
  if ($wrong) { throw "The release does not build: $wrong" }
  $list = [IO.File]::ReadAllText("$tmp/plain/SHA256SUMS")
  $hash = '[0-9a-f]{64}'
  if ($list -cnotmatch "\A$hash  install\.sh\n$hash  mohurd_v0\.0\.0_linux_amd64\n$hash  mohurd_v0\.0\.0_linux_arm64\n\z") { throw "The list is not of the three files, in sha256sum's form: $list" }

  # Each of these changes the bytes, or breaks the build, if it is let
  # through. Go 1.21.0 stands for any Go but go.mod's; a workspace that does
  # not hold this module stops any build in it.
  $stored = "GOARM64=v9.0`nGOFIPS140=latest`nGOFLAGS=-race`n"
  Write-Lf "$tmp/config/go/env" $stored
  Write-Lf "$tmp/stored" $stored
  Write-Lf "$tmp/go.work" "go 1.21`n"
  $settings = [ordered]@{
    'go env -w'            = @{ XDG_CONFIG_HOME = "$tmp/config"; APPDATA = "$tmp/config" }
    'the file GOENV names' = @{ GOENV = "$tmp/stored" }
    'the shell'            = @{ GOAMD64 = 'v3'; GOARM64 = 'v9.0'; GOFLAGS = '-race'; GOFIPS140 = 'latest'; CGO_ENABLED = '1'; CC = 'nosuch'; GOOS = 'plan9'; GOARCH = 's390x'
      GOTOOLCHAIN = 'go1.21.0'; GOROOT = "$tmp/none"; GOWORK = "$tmp/go.work"; GO111MODULE = 'off'; GOEXPERIMENT = 'nosuch'; GO_EXTLINK_ENABLED = '1'; GODEBUG = 'http2client=0,tls10server=1' }
    # A Go that has to fetch the one go.mod names passes over GOROOT; that
    # one itself does not.
    "GOROOT for go.mod's own Go" = @{ PATH = (Join-Path $own 'bin') + [IO.Path]::PathSeparator + $env:PATH; GOROOT = "$tmp/none" }
  }
  function Show-Same([string]$why, [string]$wrong) {
    if (-not $wrong -and [IO.File]::ReadAllText("$tmp/set/SHA256SUMS") -cne $list) { $wrong = "it changed the release:`n$([IO.File]::ReadAllText("$tmp/set/SHA256SUMS"))" }
    Show "the same files, whatever $why" $wrong
    if (Test-Path "$tmp/set") { Remove-Item -Recurse -Force "$tmp/set" }
  }
  foreach ($name in $settings.Keys) { Show-Same "$name says" (Invoke-Build 'set' $settings[$name]) }

  # Go looks for a workspace in every folder above. Here a checkout of this
  # commit lies in a folder that holds one (C145).
  $above = Join-Path $tmp 'above'
  git clone -q --no-local $root "$above/mohur"
  if ($LASTEXITCODE) { throw 'git could not clone the checkout.' }
  git -C "$above/mohur" checkout -q --detach (git -C $root rev-parse HEAD)
  if ($LASTEXITCODE) { throw 'the clone does not hold the commit.' }
  Write-Lf "$above/go.work" "go 1.21`n"
  Show-Same 'a folder above holds' (Invoke-Build 'set' @{} '' "$above/mohur")

  # These change no byte: they say whether what is downloaded is checked, or how
  # a Go runs. So the go that the build starts is asked what it was given.
  $unseen = @{ GOSUMDB = 'off'; GONOSUMDB = '*'; GOPRIVATE = '*'; GONOPROXY = '*'; GOINSECURE = '*'; GODEBUG = 'http2client=0' }
  $global:MohurGo = @(Get-Command go -CommandType Application)[0].Source
  $global:MohurAsked = @{}
  function global:go {
    foreach ($k in $global:MohurUnseen) { if ([Environment]::GetEnvironmentVariable($k)) { $global:MohurAsked["go $($args[0]) with $k"] = 1 } }
    $global:MohurAsked["go $($args[0])"] = 1
    & $global:MohurGo @args
  }
  $global:MohurUnseen = @($unseen.Keys)
  $wrong = Invoke-Build unseen $unseen
  Remove-Item function:go
  $seen = @($global:MohurAsked.Keys | Sort-Object) -join ', '
  if (-not $wrong -and $seen -cne 'go build, go env') { $wrong = "it ran $seen" }
  Show 'whatever is fetched is checked, whatever the shell says' $wrong

  # What the build says about itself: four lines that every build of the
  # commit shares, and three more, and a place on the list, in the workflow.
  $go = (Select-String -Path (Join-Path $root 'go.mod') -Pattern '^go (\S+)').Matches[0].Groups[1].Value
  $script = (Get-FileHash -Algorithm SHA256 (Join-Path $PSScriptRoot 'release-build.ps1')).Hash.ToLower()
  $says = "tag v0.0.0`ncommit $(git -C $root rev-parse HEAD)`ntoolchain go$go`nbuildscript $script`n"
  $wrong = ''; if ([IO.File]::ReadAllText("$tmp/plain/BUILD") -cne $says) { $wrong = [IO.File]::ReadAllText("$tmp/plain/BUILD") }
  Show 'BUILD names the version, the commit, the Go and the script' $wrong
  $wrong = Invoke-Build run @{ RUNNER_OS = 'Linux'; RUNNER_ARCH = 'X64' } 4711
  if (-not $wrong) {
    $record = [IO.File]::ReadAllText("$tmp/run/BUILD")
    $hash = (Get-FileHash -Algorithm SHA256 "$tmp/run/BUILD").Hash.ToLower()
    if (-not $record.StartsWith($says, [StringComparison]::Ordinal) -or $record.Substring($says.Length) -cnotmatch '\Agoroot \S+\nrunner Linux X64\nworkflow 4711\n\z') { $wrong = $record }
    elseif ([IO.File]::ReadAllText("$tmp/run/SHA256SUMS") -cne "$hash  BUILD`n$list") { $wrong = [IO.File]::ReadAllText("$tmp/run/SHA256SUMS") }
  }
  Show "the workflow's build adds its run, and BUILD to the list" $wrong
  New-Item -ItemType Directory -Force (Split-Path -Parent $out) | Out-Null
  Copy-Item -Recurse "$tmp/plain" $out
} finally {
  Remove-Item function:go -ErrorAction SilentlyContinue
  Remove-Variable -Scope Global MohurGo, MohurAsked, MohurUnseen -ErrorAction SilentlyContinue
  Remove-Item -Recurse -Force $tmp
}
if ($failed) { throw "release-build.ps1 did the wrong thing in $failed case(s)." }
Write-Host 'The release is the same whatever the machine is set to.'
