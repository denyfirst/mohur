# Builds a Mohur release: the server binaries, so that any machine with the
# same source gets the same bytes, and the install script as it is in the
# source. It writes SHA256SUMS over them for denyfirst's release key to sign,
# and BUILD, which says how they were built. Nothing is signed or published
# here; docs/RELEASING.md has the steps.
# It runs in Windows PowerShell and in PowerShell on Linux. CI builds with it
# on both on every change; build-release.yml builds each tag with it, and
# release.ps1 and the Reproduce workflow rebuild each release with it.
#
#   ./scripts/release-build.ps1 -Version v0.1.0           # from the tagged commit
#   ./scripts/release-build.ps1 -Version v0.1.0 -DryRun   # any clean commit
# A -rcN version is the dry run of the procedure: its files are named so that
# no server takes them for a release.
#
# BUILD names the version, the commit, the Go and this script: the same for
# every build of a tag. The workflow that builds a draft gives its run, which
# adds what only that machine can say and puts BUILD on the list, so that the
# signature covers it. Any other build leaves BUILD beside the list, and
# release.ps1 and release-verify.sh hold the draft's against it.
param(
  [Parameter(Mandatory)][ValidatePattern('(?-i)\Av[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(-rc[0-9]{1,3})?\z')][string]$Version,
  [ValidatePattern('\A[0-9]{1,20}\z')][string]$Workflow,
  [switch]$DryRun
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
# Every Go setting that can change the bytes, or what vouches for the modules
# and the Go they are built with, is set here, not taken from the machine: its
# shell, what `go env -w` stored, or a go.work in a folder above, which would
# build other copies of the modules than go.sum names. No build shows GODEBUG or
# the last five, which only matter while a module or the Go is downloaded.
$vars = 'GOENV', 'GOROOT', 'GOTOOLCHAIN', 'GOWORK', 'GO111MODULE', 'GOFLAGS', 'CGO_ENABLED', 'GO_EXTLINK_ENABLED', 'GOOS', 'GOARCH', 'GOAMD64', 'GOARM64',
  'GOEXPERIMENT', 'GOFIPS140', 'GODEBUG', 'GOSUMDB', 'GONOSUMDB', 'GOPRIVATE', 'GONOPROXY', 'GOINSECURE'
# What this checkout holds besides HEAD, or otherwise than it, asked with a list
# of files made anew: release.ps1 says why.
function Get-Changes {
  $index = Join-Path ([IO.Path]::GetTempPath()) "mohur-index-$([guid]::NewGuid())"
  $before = $env:GIT_INDEX_FILE
  $env:GIT_INDEX_FILE = $index
  try {
    git read-tree HEAD
    if (-not $LASTEXITCODE) { git -c core.fsmonitor=false status --porcelain --untracked-files=all --ignored=matching }
  } finally {
    Set-Item Env:GIT_INDEX_FILE $before
    Remove-Item -Force $index -ErrorAction SilentlyContinue
  }
}
$saved = @{}
foreach ($k in $vars) { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
try {
  # The build compiles a file nobody committed as readily as one somebody did,
  # and one that .gitignore or this machine's own excludes hide as readily as
  # one git shows. Only .work, where this writes, may lie here; a dry run
  # passes over hidden files, such as the app's node_modules.
  $changes = @(Get-Changes)
  if ($LASTEXITCODE) { throw 'git could not say whether the working tree has changes.' }
  $changes = @($changes | Where-Object { $_ -cne '!! .work/' -and -not ($DryRun -and $_ -clike '!! *') })
  if ($changes.Count) { throw "The working tree has changes: $($changes -join ', '). A release is built from a clean commit; a line with !! is a file git ignores." }
  if (-not $DryRun) {
    $tags = @(git tag --points-at HEAD)
    if ($tags -notcontains $Version) { throw "HEAD is not tagged $Version. Check out the tag, or pass -DryRun." }
  }
  $out = Join-Path $root ".work/release/$Version"
  if (Test-Path $out) { throw "$out exists; move it away first." }

  # The Go that go.mod names, whichever is installed, and Go's defaults for
  # the rest. The same flags everywhere: no cgo, no paths, no VCS stamp, no
  # build id.
  $line = Select-String -Path go.mod -Pattern '^go (\d+\.\d+\.\d+)\s*$' -CaseSensitive | Select-Object -First 1
  if (-not $line) { throw 'go.mod names no exact Go version.' }
  $go = 'go' + $line.Matches[0].Groups[1].Value
  foreach ($k in $vars) { Set-Item "Env:$k" $null }
  $env:GOENV = 'off'
  $env:GOTOOLCHAIN = $go
  $env:GOWORK = 'off'
  $env:GO111MODULE = 'on'
  $env:CGO_ENABLED = '0'
  $env:GOOS = 'linux'
  $env:GOFLAGS = '-trimpath -buildvcs=false -mod=readonly'
  $have = go env GOVERSION
  if ($LASTEXITCODE -or $have -ne $go) { throw "A release is built with $go; go reports '$have'." }

  New-Item -ItemType Directory -Force $out | Out-Null
  foreach ($arch in 'amd64', 'arm64') {
    $env:GOARCH = $arch
    $name = "mohurd_${Version}_linux_$arch"
    go build -ldflags "-s -w -buildid= -X main.version=$Version" -o (Join-Path $out $name) ./cmd/mohurd
    if ($LASTEXITCODE) { throw "The $arch build failed." }
  }
  # On the signed list, so the lines in docs/INSTALL.md check it before it
  # runs as root. .gitattributes gives it LF line ends on every machine.
  Copy-Item (Join-Path $root 'scripts/install.sh') (Join-Path $out 'install.sh')

  # Before the list, which then covers it.
  $record = @("tag $Version", "commit $(git rev-parse HEAD)", "toolchain $go", "buildscript $((Get-FileHash $PSCommandPath -Algorithm SHA256).Hash.ToLower())")
  if ($Workflow) { $record += "goroot $(go env GOROOT)", "runner $env:RUNNER_OS $env:RUNNER_ARCH", "workflow $Workflow" }
  [IO.File]::WriteAllText((Join-Path $out 'BUILD'), (($record -join "`n") + "`n"))

  # sha256sum's format, sorted by name, LF line ends.
  $lines = Get-ChildItem $out -File | Where-Object { $Workflow -or $_.Name -cne 'BUILD' } | Sort-Object Name |
    ForEach-Object { '{0}  {1}' -f (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower(), $_.Name }
  [IO.File]::WriteAllText((Join-Path $out 'SHA256SUMS'), (($lines -join "`n") + "`n"))
  Get-Content (Join-Path $out 'SHA256SUMS')
  Write-Host ''
  Get-Content (Join-Path $out 'BUILD')
  Write-Host ''
  Write-Host "Built with $go from $(git rev-parse HEAD) in $out."
} finally {
  # One that was not there goes: [Environment]::SetEnvironmentVariable would
  # leave it behind, empty, in a newer PowerShell.
  foreach ($k in $vars) { Set-Item "Env:$k" $saved[$k] }
  Pop-Location
}
